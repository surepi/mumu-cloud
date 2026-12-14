package platform

import (
	"context"
	"mumu-cloud/internal/hostops"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestMonthlyDeliveryAndIncidents(t *testing.T) {
	db := isolatedDB(t)
	ctx := context.Background()
	const password = "isolated-operations-password"
	if err := CreateAdmin(ctx, db, "operator", password); err != nil {
		t.Fatal(err)
	}
	web := os.Getenv("MUMU_TEST_WEB_ROOT")
	if web == "" {
		web = filepath.Join("..", "..", "..", "mumu_cloud", "static")
	}
	app := New(db, false)
	handler, err := app.Handler(web)
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(handler)
	defer server.Close()
	admin, renter, agent := newTester(server.URL), newTester(server.URL), newTester(server.URL)
	admin.login(t, "operator", password)
	tenant := decode[map[string]string](t, admin.request(t, "POST", "/api/v1/admin/users",
		map[string]string{"username": "tenant-a", "password": password, "role": "tenant"}, nil, 201))
	renter.login(t, "tenant-a", password)
	host := decode[map[string]string](t, admin.request(t, "POST", "/api/v1/admin/hosts",
		map[string]string{"name": "operations-host"}, nil, 201))
	agent.token = host["token"]

	rep := report{RunID: id(), Version: "test", Power: true, Bindings: map[string]string{"win-0": "100", "win-1": "101"}, Ops: hostops.Info{Templates: []string{"clone-0-100"}}, Instances: []reportedInstance{{Local: "win-0", Index: "0", Name: "Template", State: "ready"}, {Local: "win-1", Index: "1", Name: "Phone", State: "ready"}}}
	sync := func() { agent.request(t, "POST", "/agent/v1/sync", rep, nil, 200) }
	sync()
	pool := func() []poolDevice {
		return decode[[]poolDevice](t, admin.request(t, "GET", "/api/v1/admin/rental-pool", nil, nil, 200))
	}
	for _, d := range pool() {
		path := "/api/v1/admin/rental-pool/" + d.ID
		admin.request(t, "POST", path+"/enroll", nil, nil, 204)
		admin.request(t, "POST", path+"/confirm-cleanup", map[string]bool{"cleaned": true}, nil, 204)
		if d.Index == "0" {
			admin.request(t, "POST", "/api/v1/admin/rentals", map[string]any{"instance_id": d.ID, "tenant_id": tenant["id"], "ends_at": time.Now().Add(time.Hour)}, nil, 201)
		}
	}
	if _, err := db.Exec(ctx, `UPDATE hosts SET template_identity='100' WHERE id=$1`, host["id"]); err != nil {
		t.Fatal(err)
	}
	rep.Instances[0].State = "stopped"
	rep.Instances[1].State = "unknown"
	rep.Instances[1].Fault = "5037 test"
	sync()
	admin.request(t, "POST", "/api/v1/admin/hosts/"+host["id"]+"/jobs", hostJobRequest{Kind: "provision", Template: "clone-0-100"}, nil, 409)
	for _, d := range pool() {
		if d.Index == "0" && (!d.Reserved || d.FaultAt != nil) || d.Index == "1" && (d.FaultKind != "adb_server" || d.Ready) {
			t.Fatal(d)
		}
	}
	rep.Instances[1].Fault = ""
	sync()
	for _, d := range pool() {
		if d.Index == "1" && d.FaultKind != "adb_device" {
			t.Fatal(d)
		}
	}
	rep.Instances[1].State = "ready"
	rep.Instances[1].Capture = "error"
	sync()
	for _, d := range pool() {
		if d.Index == "1" && (d.FaultKind != "capture" || d.RecoveredAt != nil) {
			t.Fatal(d)
		}
	}
	rep.Instances[1].Capture = "capturing"
	sync()
	for _, d := range pool() {
		if d.Index == "1" && (!d.Ready || d.RecoveredAt == nil) {
			t.Fatal(d)
		}
	}
	plan := decode[map[string]string](t, admin.request(t, "POST", "/api/v1/admin/plans", map[string]any{"cents": 9900, "instructions": "test only"}, nil, 201))["id"]
	leases := func() []rental {
		return decode[[]rental](t, renter.request(t, "GET", "/api/v1/rentals", nil, nil, 200))
	}
	original := leases()[0]
	renter.request(t, "POST", "/api/v1/rentals/"+original.ID+"/return", nil, nil, 404)
	order := map[string]string{"plan_id": plan, "request_id": id(), "renew_id": original.ID}
	place := func(status int) []byte { return renter.request(t, "POST", "/api/v1/orders", order, nil, status) }
	place(409)
	order["renew_id"] = ""
	tx, err := db.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	_, err = app.allocateDevice(ctx, tx, "auto")
	if err != nil {
		tx.Rollback(ctx)
		t.Fatal(err)
	}
	place(409)
	tx.Rollback(ctx)
	buy := func() string { return decode[map[string]string](t, place(201))["id"] }
	key := buy()
	if buy() != key {
		t.Fatal("duplicate order")
	}
	order["request_id"] = id()
	other := buy()
	confirm := func(k, reference string, status int) {
		admin.request(t, "POST", "/api/v1/admin/orders/"+k+"/confirm", map[string]string{"receipt": reference}, nil, status)
	}
	confirmOn := func(k, reference, device string, status int) {
		admin.request(t, "POST", "/api/v1/admin/orders/"+k+"/confirm", map[string]string{"receipt": reference, "instance_id": device}, nil, status)
	}
	phone := pool()[1].ID
	confirmOn(key, "first", original.InstanceID, 409)
	confirmOn(key, "first", "missing", 409)
	confirmOn(key, "first", phone, 204)
	confirmOn(key, "first", phone, 204)
	confirmOn(key, "first", original.InstanceID, 409)
	confirmOn(other, "second", phone, 409)
	confirm(key, "first", 204)
	confirm(key, "first", 204)
	confirm(other, "second", 409)
	renter.request(t, "POST", "/api/v1/orders/"+other+"/cancel", nil, nil, 204)
	current := leases()
	if len(current) != 2 || current[1].InstanceID != phone || current[0].ID != original.ID || !current[0].Reserved || current[1].EndsAt.Sub(current[1].StartsAt) != 720*time.Hour {
		t.Fatal(current)
	}
	order["renew_id"] = current[1].ID
	order["request_id"] = id()
	renew := buy()
	confirmOn(renew, "second", original.InstanceID, 409)
	confirm(renew, "first", 409)
	confirm(renew, "second", 204)
	confirm(renew, "second", 204)
	if leases()[1].EndsAt.Sub(current[1].EndsAt) != 720*time.Hour {
		t.Fatal("renewal not applied exactly once")
	}
	shop := decode[struct {
		Orders []map[string]any
		Plans  []map[string]any
	}](t, renter.request(t, "GET", "/api/v1/shop", nil, nil, 200))
	if len(shop.Orders) != 3 || len(shop.Plans) != 1 || shop.Orders[0]["receipt"] != nil {
		t.Fatal(shop)
	}
	detailPath := "/api/v1/admin/tenants/" + tenant["id"]
	renter.request(t, "GET", detailPath, nil, nil, 403)
	admin.request(t, "GET", detailPath+"?page=0", nil, nil, 422)
	admin.request(t, "GET", detailPath+"?history=invalid", nil, nil, 422)
	admin.request(t, "GET", "/api/v1/admin/tenants/missing", nil, nil, 404)
	type details struct {
		Total   int
		Rentals []struct {
			ID        string
			Remaining int `json:"remaining_seconds"`
			Reserved  bool
		}
		Orders []struct {
			ID, Receipt string
			Granted     *time.Time `json:"granted_until"`
		}
	}
	readDetail := func(path string) details { return decode[details](t, admin.request(t, "GET", path, nil, nil, 200)) }
	d := readDetail(detailPath)
	if d.Total != 3 || len(d.Orders) != 3 || len(d.Rentals) != 2 || !d.Rentals[0].Reserved || d.Rentals[1].Remaining <= 0 ||
		d.Orders[2].Granted == nil || !d.Orders[2].Granted.Equal(current[1].EndsAt) {
		t.Fatal(d)
	}
	renewed := readDetail(detailPath + "?history=renewals")
	if renewed.Total != 1 || len(renewed.Orders) != 1 || renewed.Orders[0].ID != renew || renewed.Orders[0].Receipt != "second" ||
		renewed.Orders[0].Granted == nil || !renewed.Orders[0].Granted.Equal(leases()[1].EndsAt) {
		t.Fatal(renewed)
	}
	if page := readDetail(detailPath + "?page=2&size=1"); page.Total != 3 || len(page.Orders) != 1 || page.Orders[0].ID != other {
		t.Fatal(page)
	}
	second := decode[map[string]string](t, admin.request(t, "POST", "/api/v1/admin/users", map[string]string{"username": "tenant-b", "password": password, "role": "tenant"}, nil, 201))
	if empty := readDetail("/api/v1/admin/tenants/" + second["id"]); empty.Total != 0 || len(empty.Orders) != 0 || len(empty.Rentals) != 0 {
		t.Fatal(empty)
	}

	// Reuse a manually cleaned device via the original receipt-only API.
	renter.request(t, "POST", "/api/v1/rentals/"+current[1].ID+"/return", nil, nil, 204)
	if after := readDetail(detailPath); len(after.Rentals) != 1 || after.Total != 3 {
		t.Fatal(after)
	}
	order["renew_id"] = ""
	order["request_id"] = id()
	place(409)
	admin.request(t, "POST", "/api/v1/admin/rental-pool/"+phone+"/confirm-cleanup", map[string]bool{"cleaned": true}, nil, 204)
	confirm(buy(), "third", 204)
	if active := leases(); len(active) != 2 || active[1].InstanceID != phone || active[1].ID == current[1].ID {
		t.Fatal(active)
	}
	var jobs int
	if err := db.QueryRow(ctx, "SELECT count(*) FROM host_jobs").Scan(&jobs); err != nil || jobs != 0 {
		t.Fatal("unexpected provisioning", jobs, err)
	}
}

func TestAllocatorBalancesHostsAndSkipsBusyStock(t *testing.T) {
	db := isolatedDB(t)
	ctx := context.Background()
	app := New(db, false)
	if _, err := db.Exec(ctx, `
 INSERT INTO hosts(id,name,token_hash,last_seen,discovery_ok) VALUES
 ('h1','one','first',now(),true),('h2','two','second',now(),true);
 INSERT INTO instances(id,host_id,local_id,name,vm_index,state,capture_state,last_seen) VALUES
 ('a','h1','win-1','one','1','ready','idle',now()),
 ('b','h1','win-2','two','2','ready','idle',now()),
 ('c','h2','win-1','three','1','ready','idle',now());
 INSERT INTO rental_pool(instance_id,state) VALUES ('a','leased'),('b','available'),('c','available');`); err != nil {
		t.Fatal(err)
	}
	tx, err := db.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	if got, err := app.allocateDevice(ctx, tx, "b"); err != nil || got != "b" {
		t.Fatal(got, err)
	}
	if got, err := app.allocateDevice(ctx, tx, "auto"); err != nil || got != "c" {
		t.Fatal(got, err)
	}
	if _, err := tx.Exec(ctx, `INSERT INTO instance_power_tasks(id,instance_id,run_id,action,status) VALUES('task','c','run','shutdown','queued')`); err != nil {
		t.Fatal(err)
	}
	if got, err := app.allocateDevice(ctx, tx, "c"); err == nil || got != "" {
		t.Fatal("busy device silently substituted", got, err)
	}
	if got, err := app.allocateDevice(ctx, tx, "auto"); err != nil || got != "b" {
		t.Fatal(got, err)
	}
	if _, err := tx.Exec(ctx, `UPDATE hosts SET last_seen=now()-interval '2 hours' WHERE id='h1'`); err != nil {
		t.Fatal(err)
	}
	if got, err := app.allocateDevice(ctx, tx, "auto"); err == nil || got != "" {
		t.Fatal(got, err)
	}
}
