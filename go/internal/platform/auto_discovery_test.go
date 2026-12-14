package platform

import (
	"context"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"mumu-cloud/internal/hostops"
)

func TestDiscoveredInstancePoolLifecycle(t *testing.T) {
	db := isolatedDB(t)
	ctx := context.Background()
	const password = "isolated-auto-discovery-password"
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
	admin, agent := newTester(server.URL), newTester(server.URL)
	admin.login(t, "operator", password)
	host := decode[map[string]string](t, admin.request(t, "POST", "/api/v1/admin/hosts", map[string]string{"name": "windows"}, nil, 201))
	agent.token = host["token"]
	tenant := decode[map[string]string](t, admin.request(t, "POST", "/api/v1/admin/users",
		map[string]string{"username": "renter", "password": password, "role": "tenant"}, nil, 201))
	run := id()
	heartbeat := func(timestamp, state string) {
		t.Helper()
		local := hostops.DiscoveredID("6", timestamp)
		agent.request(t, "POST", "/agent/v1/sync", report{
			RunID: run, Version: "auto-discovery-test", Ops: hostops.Info{AutoDiscover: true},
			Bindings: map[string]string{"win-0": "100", local: timestamp},
			Instances: []reportedInstance{
				{Local: "win-0", Name: "Existing", Index: "0", State: "ready"},
				{Local: local, Name: "New", Index: "6", State: state, AutoDiscovered: true},
			},
		}, nil, 200)
	}
	device := func(state string) poolDevice {
		t.Helper()
		devices := decode[[]poolDevice](t, admin.request(t, "GET", "/api/v1/admin/rental-pool", nil, nil, 200))
		at := slices.IndexFunc(devices, func(item poolDevice) bool { return item.Index == "6" && item.State == state })
		if at < 0 || !devices[at].AutoDiscovered {
			t.Fatalf("expected discovered instance in state %s: %+v", state, devices)
		}
		return devices[at]
	}
	setAutoPool := func(enabled bool) {
		t.Helper()
		admin.request(t, "PUT", "/api/v1/admin/hosts/"+host["id"]+"/auto-pool", map[string]bool{"enabled": enabled}, nil, 204)
		hosts := decode[[]struct {
			AutoPool bool `json:"auto_pool"`
		}](t, admin.request(t, "GET", "/api/v1/admin/hosts", nil, nil, 200))
		if len(hosts) != 1 || hosts[0].AutoPool != enabled {
			t.Fatalf("wrong host setting: %+v", hosts)
		}
	}

	heartbeat("600", "ready")
	first := device("unlisted")
	setAutoPool(true)
	heartbeat("600", "stopped")
	if pending := device("unlisted"); pending.ID != first.ID || pending.Ready {
		t.Fatalf("stopped instance was made available: %+v", pending)
	}
	heartbeat("600", "ready")
	heartbeat("600", "ready")
	if ready := device("available"); ready.ID != first.ID || !ready.Ready {
		t.Fatalf("heartbeat lost the original identity: %+v", ready)
	}

	lease := decode[map[string]any](t, admin.request(t, "POST", "/api/v1/admin/rentals", map[string]string{
		"instance_id": first.ID, "tenant_id": tenant["id"], "ends_at": time.Now().Add(time.Hour).Format(time.RFC3339),
	}, nil, 201))
	heartbeat("601", "ready")
	second := device("available")
	if second.ID == first.ID {
		t.Fatal("recreated instance reused the leased identity")
	}
	if leased := device("leased"); leased.ID != first.ID || leased.Ready || leased.RentalID == nil || *leased.RentalID != lease["id"] {
		t.Fatalf("original lease or its instance changed: %+v", leased)
	}

	setAutoPool(false)
	heartbeat("602", "ready")
	if next := device("unlisted"); next.ID == first.ID || next.ID == second.ID {
		t.Fatalf("wrong identity after disabling automatic enrollment: %+v", next)
	}
	if current := device("available"); current.ID != second.ID {
		t.Fatalf("disabling auto pool removed an enrolled instance: %+v", current)
	}
	var count int
	if err := db.QueryRow(ctx, `SELECT count(*) FROM audit WHERE action='pool.auto_enrolled'`).Scan(&count); err != nil || count != 2 {
		t.Fatalf("automatic enrollment was not idempotent: count=%d, err=%v", count, err)
	}
	if err := db.QueryRow(ctx, `SELECT count(*) FROM rental_pool p JOIN instances i ON i.id=p.instance_id
		WHERE i.local_id='win-0'`).Scan(&count); err != nil || count != 0 {
		t.Fatalf("existing fixed binding was automatically enrolled: count=%d, err=%v", count, err)
	}
}
