package platform

import (
	"context"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestAlertLifecycleAndReminders(t *testing.T) {
	db := isolatedDB(t)
	ctx := context.Background()
	const password = "test-alert-password"
	if err := CreateAdmin(ctx, db, "operator", password); err != nil {
		t.Fatal(err)
	}
	app := New(db, false)
	handler, err := app.Handler(filepath.Join("..", "..", "..", "mumu_cloud", "static"))
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(handler)
	defer srv.Close()
	admin, tenant := newTester(srv.URL), newTester(srv.URL)
	admin.login(t, "operator", password)
	admin.request(t, "POST", "/api/v1/admin/users", map[string]string{"username": "tenant", "password": password, "role": "tenant"}, nil, 201)
	tenant.login(t, "tenant", password)
	exec := func(sql string) {
		t.Helper()
		if _, err := db.Exec(ctx, sql); err != nil {
			t.Fatal(err)
		}
	}
	exec(`INSERT INTO hosts(id,name,token_hash,last_seen,discovery_ok,agent_info) VALUES
 ('h','host','hash',now(),true,'{"metrics":{"disk_used":90,"disk_total":100}}'),
 ('never','unpaired','new',NULL,false,'{}'),('disabled','disabled',NULL,now()-interval '1 hour',false,'{}');
 INSERT INTO instances(id,host_id,local_id,name,vm_index,state,capture_state,fault_kind,fault_at) VALUES
 ('a','h','a','a','1','unknown','idle','adb_server',now()),
 ('b','h','b','b','2','unknown','idle','adb_server',now()),
 ('c','h','c','c','3','stopped','idle','adb_device',now());
 INSERT INTO rental_pool(instance_id,state) VALUES('a','leased');
 INSERT INTO rentals(id,instance_id,tenant_id,starts_at,ends_at) SELECT 'r','a',id,now()-interval '1 day',now()+interval '72 hours' FROM users WHERE role='tenant'`)
	const path = "/api/v1/admin/alerts"
	tenant.request(t, "GET", path, nil, nil, 403)
	type event struct {
		Kind, Affected string
		Recovered      *time.Time `json:"recovered_at"`
	}
	check := func(open, closed int) []event {
		t.Helper()
		if err := app.checkAlerts(ctx); err != nil {
			t.Fatal(err)
		}
		result := decode[struct{ Items []event }](t, admin.request(t, "GET", path, nil, nil, 200))
		n := 0
		for _, e := range result.Items {
			if e.Recovered == nil {
				n++
			}
		}
		if n != open || len(result.Items)-n != closed {
			t.Fatalf("want %d/%d got %+v", open, closed, result)
		}
		return result.Items
	}
	mature := func() {
		exec("UPDATE host_alerts SET started_at=now()-interval '61 seconds' WHERE notified_at IS NULL")
	}
	check(0, 0)
	exec("UPDATE instances SET state='ready' WHERE id IN ('a','b')")
	check(0, 0)
	mature()
	exec("UPDATE host_alerts SET sampled_at=now()-interval '1 hour'")
	check(0, 0)
	mature()
	if events := check(1, 0); events[0].Kind != "disk" {
		t.Fatal(events)
	}
	exec("UPDATE instances SET state='unknown' WHERE id IN ('a','b')")
	check(1, 0)
	mature()
	if events := check(2, 0); events[0].Affected != "1, 2" {
		t.Fatal(events)
	}
	check(2, 0)
	exec("UPDATE hosts SET last_seen=now()-interval '2 minutes',agent_info='{}' WHERE id='h'")
	check(2, 0)
	mature()
	check(3, 0)
	exec("UPDATE hosts SET last_seen=now() WHERE id='h'; UPDATE instances SET state='ready'")
	check(1, 2)
	exec(`UPDATE hosts SET agent_info='{"metrics":{"disk_used":50,"disk_total":100}}' WHERE id='h'`)
	check(0, 3)
	reminder := func(want int) {
		t.Helper()
		leases := decode[[]rental](t, tenant.request(t, "GET", "/api/v1/rentals", nil, nil, 200))
		pool := decode[[]poolDevice](t, admin.request(t, "GET", "/api/v1/admin/rental-pool", nil, nil, 200))
		if len(leases) != 1 || leases[0].ReminderDays != want || pool[0].ReminderDays != want {
			t.Fatal(leases, pool)
		}
	}
	reminder(3)
	exec("UPDATE rentals SET ends_at=now()+interval '24 hours'")
	reminder(1)
	exec("UPDATE rentals SET ends_at=now()+interval '30 days'")
	reminder(0)
	exec("UPDATE instances SET state='unknown',fault_kind='adb_device' WHERE id='b'")
	check(0, 3)
	mature()
	if events := check(1, 3); events[0].Kind != "adb_device" {
		t.Fatal(events)
	}
	exec("UPDATE instances SET state='ready' WHERE id='b'")
	check(0, 4)
	tenant.request(t, "POST", "/api/v1/rentals/r/return", nil, nil, 204)
	if leases := decode[[]rental](t, tenant.request(t, "GET", "/api/v1/rentals", nil, nil, 200)); len(leases) != 0 {
		t.Fatal(leases)
	}
}

func TestBackupHealth(t *testing.T) {
	p := filepath.Join(t.TempDir(), "status")
	if readBackupHealth(p, time.Now()) != nil {
		t.Fatal("unexpected marker")
	}
	for _, state := range []string{"ok", "failed", "unknown"} {
		if err := os.WriteFile(p, []byte(state+"\n"), 0600); err != nil {
			t.Fatal(err)
		}
		if got := readBackupHealth(p, time.Now()); got.State != state {
			t.Fatal(got)
		}
		if state == "ok" && readBackupHealth(p, time.Now().Add(37*time.Hour)).State != "overdue" {
			t.Fatal("missed stale backup")
		}
	}
}
