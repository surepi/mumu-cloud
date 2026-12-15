package platform

import (
	"context"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestRentalServiceLifecycle(t *testing.T) {
	db := isolatedDB(t)
	ctx := context.Background()
	const password = "isolated-rental-service-password"
	if err := CreateAdmin(ctx, db, "operator", password); err != nil {
		t.Fatal(err)
	}
	app := New(db, false)
	handler, err := app.Handler(filepath.Join("..", "..", "..", "mumu_cloud", "static"))
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(handler)
	defer server.Close()
	admin, renter := newTester(server.URL), newTester(server.URL)
	admin.login(t, "operator", password)
	tenant := decode[map[string]string](t, admin.request(t, "POST", "/api/v1/admin/users", map[string]string{"username": "renter", "password": password, "role": "tenant"}, nil, 201))["id"]
	renter.login(t, "renter", password)
	exec := func(sql string) {
		t.Helper()
		if _, err := db.Exec(ctx, sql); err != nil {
			t.Fatal(err)
		}
	}
	exec(`INSERT INTO hosts(id,name,token_hash,last_seen,discovery_ok,template_identity) VALUES
 ('h1','one','first',now(),true,'100'),('h2','two','second',now(),true,NULL);
 INSERT INTO instances(id,host_id,local_id,name,vm_index,state,capture_state,last_seen) VALUES
 ('zero','h1','win-0','Template','0','ready','idle',now()),
 ('a','h1','win-1','A','1','ready','idle',now()),
 ('b','h2','win-1','B','1','ready','idle',now()),
 ('c','h2','win-2','C','2','ready','idle',now());
 INSERT INTO rental_pool(instance_id,state) VALUES ('zero','leased'),('a','available'),('b','available');
 INSERT INTO rentals(id,instance_id,tenant_id,starts_at,ends_at) SELECT 'reserved','zero',id,now(),now()+interval '1 day' FROM users WHERE role='tenant';`)
	pool := func(key string) poolDevice {
		t.Helper()
		for _, d := range decode[[]poolDevice](t, admin.request(t, "GET", "/api/v1/admin/rental-pool", nil, nil, 200)) {
			if d.ID == key {
				return d
			}
		}
		t.Fatal(key)
		return poolDevice{}
	}
	maintenance := func(key string, on bool, status int) {
		t.Helper()
		admin.request(t, "PUT", "/api/v1/admin/instances/"+key+"/maintenance", map[string]any{"enabled": on, "reason": "inspection"}, nil, status)
	}
	maintenance("zero", true, 409)
	maintenance("c", true, 204)
	if d := pool("c"); d.Maintenance != "inspection" || d.MaintenanceAt == nil || d.MaintenanceBy == nil || *d.MaintenanceBy != "operator" || d.Ready || d.State != "cleaning" {
		t.Fatal(d)
	}
	plan := decode[map[string]string](t, admin.request(t, "POST", "/api/v1/admin/plans", map[string]any{"cents": 9900, "instructions": "test"}, nil, 201))["id"]
	buy := func(renew string) string {
		return decode[map[string]string](t, renter.request(t, "POST", "/api/v1/orders", map[string]string{"plan_id": plan, "request_id": id(), "renew_id": renew}, nil, 201))["id"]
	}
	confirm := func(order, device string) {
		admin.request(t, "POST", "/api/v1/admin/orders/"+order+"/confirm", map[string]string{"receipt": order, "instance_id": device}, nil, 204)
	}
	first := buy("")
	confirm(first, "a")
	lease := *pool("a").RentalID
	pending := buy(lease)
	oldEnd := *pool("a").EndsAt
	const prefix = "/api/v1/admin/rentals/"
	credit := map[string]any{"request_id": id(), "reason": "offline", "hours": 36}
	renter.request(t, "POST", prefix+lease+"/compensate", credit, nil, 403)
	admin.request(t, "POST", prefix+"reserved/compensate", credit, nil, 409)
	for range 2 {
		admin.request(t, "POST", prefix+lease+"/compensate", credit, nil, 200)
	}
	credit["hours"] = 37
	admin.request(t, "POST", prefix+lease+"/compensate", credit, nil, 409)
	end := oldEnd.Add(36 * time.Hour)
	if !pool("a").EndsAt.Equal(end) {
		t.Fatal("compensation duplicated")
	}
	preview := func(device string) string {
		return "/api/v1/previews/" + decode[map[string]string](t, renter.request(t, "POST", "/api/v1/instances/"+device+"/previews", nil, nil, 201))["id"]
	}
	path := preview("a")
	move := func(key, target string, status int) {
		t.Helper()
		admin.request(t, "POST", prefix+key+"/transfer", map[string]string{"instance_id": target}, nil, status)
	}
	renter.request(t, "POST", prefix+lease+"/transfer", map[string]string{"instance_id": "b"}, nil, 403)
	move("reserved", "b", 409)
	maintenance("b", true, 204)
	renter.request(t, "POST", "/api/v1/orders", map[string]string{"plan_id": plan, "request_id": id()}, nil, 409)
	admin.request(t, "POST", "/api/v1/admin/rentals", map[string]any{"instance_id": "b", "tenant_id": tenant, "ends_at": end}, nil, 409)
	move(lease, "b", 409)
	cleanup := func(status int) {
		admin.request(t, "POST", "/api/v1/admin/rental-pool/b/confirm-cleanup", map[string]bool{"cleaned": true}, nil, status)
	}
	cleanup(409)
	maintenance("b", false, 204)
	move(lease, "b", 409)
	cleanup(204)
	exec(`INSERT INTO instance_power_tasks(id,instance_id,run_id,action,status) VALUES ('busy','a','run','restart','running')`)
	move(lease, "b", 409)
	exec(`UPDATE instance_power_tasks SET status='succeeded' WHERE id='busy'`)
	maintenance("a", true, 204)
	if d := pool("a"); d.State != "leased" || *d.RentalID != lease {
		t.Fatal(d)
	}
	exec(`UPDATE hosts SET discovery_ok=false WHERE id='h1'`)
	// A double submission must not produce two replacement leases.
	statuses := make(chan int, 2)
	start := make(chan struct{})
	for range 2 {
		req, err := http.NewRequest(http.MethodPost, server.URL+prefix+lease+"/transfer", strings.NewReader(`{"instance_id":"b"}`))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("X-CSRF-Token", admin.csrf)
		req.Header.Set("Content-Type", "application/json")
		go func() {
			<-start
			resp, err := admin.client.Do(req)
			if err != nil {
				t.Error(err)
				statuses <- 0
				return
			}
			defer resp.Body.Close()
			statuses <- resp.StatusCode
		}()
	}
	close(start)
	codes := []int{<-statuses, <-statuses}
	slices.Sort(codes)
	if codes[0] != 201 || codes[1] != 409 {
		t.Fatal(codes)
	}
	if d := pool("a"); d.State != "cleaning" || d.RentalID != nil || d.Maintenance == "" {
		t.Fatal(d)
	}
	if d := pool("b"); d.State != "leased" || !d.EndsAt.Equal(end) || *d.Tenant != "renter" {
		t.Fatal(d)
	}
	renter.request(t, "GET", path+"/frame", nil, nil, 404)
	renter.request(t, "POST", "/api/v1/instances/a/previews", nil, nil, 404)
	preview("b")
	confirm(first, "a")
	confirm(pending, "")
	if !pool("b").EndsAt.Equal(end.Add(720 * time.Hour)) {
		t.Fatal("pending renewal lost")
	}
	exec(`UPDATE hosts SET agent_info='{"device_name":"WIN-02"}' WHERE id='h2'`)
	if pool("b").Host != "WIN-02" || pool("a").Host != "one" {
		t.Fatal("wrong device name or alias fallback")
	}
	detail := decode[struct {
		Rentals       []map[string]any
		Compensations []map[string]any
		Orders        []map[string]any
	}](t, admin.request(t, "GET", "/api/v1/admin/tenants/"+tenant, nil, nil, 200))
	activeHosts := map[string]string{}
	for _, r := range detail.Rentals {
		activeHosts[r["instance_id"].(string)] = r["host_name"].(string)
	}
	if activeHosts["b"] != "WIN-02" || activeHosts["zero"] != "one" {
		t.Fatal(activeHosts)
	}
	if len(detail.Compensations) != 1 || len(detail.Orders) != 2 || detail.Orders[0]["host_name"] != "WIN-02" || detail.Orders[1]["host_name"] != "one" {
		t.Fatal(detail)
	}
}
