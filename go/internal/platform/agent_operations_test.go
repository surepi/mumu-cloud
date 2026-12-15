package platform

import (
	"context"
	"mumu-cloud/internal/hostops"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"
)

func TestRemoteOperations(t *testing.T) {
	db := isolatedDB(t)
	ctx := context.Background()
	const pass = "operations-test-password"
	if err := CreateAdmin(ctx, db, "admin", pass); err != nil {
		t.Fatal(err)
	}
	handler, err := New(db, false).Handler(filepath.Join("..", "..", "..", "mumu_cloud", "static"))
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(handler)
	defer srv.Close()
	admin, agent, renter := newTester(srv.URL), newTester(srv.URL), newTester(srv.URL)
	admin.login(t, "admin", pass)
	admin.request(t, "POST", "/api/v1/admin/users", map[string]string{"role": "tenant", "username": "renter", "password": pass}, nil, 201)
	renter.login(t, "renter", pass)
	registered := decode[map[string]string](t, admin.request(t, "POST", "/api/v1/admin/hosts", map[string]string{"name": "windows"}, nil, 201))
	agent.token = registered["token"]
	base := "/api/v1/admin/hosts/" + registered["id"]
	current := hostops.Settings{Parallel: 8, Size: 720, FPS: 24, Bitrate: 2000, Recovery: true}
	rep := report{RunID: id(), Version: "old", Power: true, Bindings: map[string]string{"one": "100"}, Instances: []reportedInstance{{Local: "one", Name: "A", Index: "1", State: "stopped"}}}
	type response struct {
		Settings *hostops.Settings
		Paused   []string
	}
	sync := func() response { return decode[response](t, agent.request(t, "POST", "/agent/v1/sync", rep, nil, 200)) }
	sync()
	admin.request(t, "PUT", base+"/settings", current, nil, 409)
	renter.request(t, "GET", base+"/operations", nil, nil, 403)
	hosts := func() host {
		return decode[[]host](t, admin.request(t, "GET", "/api/v1/admin/hosts", nil, nil, 200))[0]
	}
	if hosts().Name != "windows" {
		t.Fatal("legacy alias missing")
	}
	rep.Ops.DeviceName = "MUMU-PC-01"
	rep.Version = "go-0.8.0"
	rep.Ops.Settings = &current
	rep.Events = []hostops.Event{{Seq: 1, At: time.Now().Unix(), Index: "1", Code: "stream_ready"}}
	sync()
	sync()
	if h := hosts(); h.Name != "MUMU-PC-01" || h.Alias != "windows" || h.ID != registered["id"] {
		t.Fatal(h)
	}
	rep.Ops.DeviceName = "MUMU-PC-02"
	sync()
	if h := hosts(); h.Name != "MUMU-PC-02" || h.ID != registered["id"] {
		t.Fatal(h)
	}
	rep.Ops.DeviceName = "invalid/name"
	sync()
	if h := hosts(); h.Name != "windows" || h.ID != registered["id"] {
		t.Fatal(h)
	}
	rep.Ops.DeviceName = "MUMU-PC-02"
	invalid := current
	invalid.Size = 0
	admin.request(t, "PUT", base+"/settings", invalid, nil, 422)
	next := current
	next.FPS = 30
	renter.request(t, "PUT", base+"/settings", next, nil, 403)
	admin.request(t, "PUT", base+"/settings", next, nil, 202)
	admin.request(t, "PUT", base+"/settings", next, nil, 409)
	next.Revision++
	got := sync()
	if got.Settings == nil || *got.Settings != next {
		t.Fatal(got)
	}
	rep.Ops.Settings = &next
	if sync().Settings != nil {
		t.Fatal("replayed applied settings")
	}
	rep.Events[0].Code = "untrusted content"
	agent.request(t, "POST", "/agent/v1/sync", rep, nil, 422)
	rep.Events = nil
	type summary struct {
		Desired, Effective hostops.Settings
		Events             []map[string]any
	}
	overview := func(index string) summary {
		return decode[summary](t, admin.request(t, "GET", base+"/operations?index="+index, nil, nil, 200))
	}
	if d := overview("1"); d.Desired != next || d.Effective != next || len(d.Events) != 1 || len(overview("2").Events) != 0 {
		t.Fatal(d)
	}
	pool := decode[[]poolDevice](t, admin.request(t, "GET", "/api/v1/admin/rental-pool", nil, nil, 200))
	device := pool[0]
	if !device.PowerAvailable || device.Binding != "100" {
		t.Fatal(device)
	}
	path := "/api/v1/admin/instances/" + device.ID
	batch := map[string]string{"binding_identity": "100", "rental_id": "old"}
	request := map[string]any{"action": "launch", "batch": batch}
	admin.request(t, "POST", path+"/power", request, nil, 409)
	batch["rental_id"] = ""
	admin.request(t, "PUT", path+"/maintenance", map[string]any{"enabled": true, "reason": "maintenance"}, nil, 204)
	if paused := sync().Paused; len(paused) != 1 || paused[0] != "one" {
		t.Fatal(paused)
	}
	admin.request(t, "POST", path+"/power", request, nil, 409)
	admin.request(t, "PUT", path+"/maintenance", map[string]any{"enabled": false}, nil, 204)
	if len(sync().Paused) != 0 {
		t.Fatal("maintenance not released")
	}
	task := decode[map[string]string](t, admin.request(t, "POST", path+"/power", request, nil, 202))
	url := path + "/power/" + task["id"]
	renter.request(t, "GET", url, nil, nil, 403)
	if decode[map[string]string](t, admin.request(t, "GET", url, nil, nil, 200))["status"] != "queued" {
		t.Fatal(task)
	}
	claim := "/agent/v1/power/claim"
	run := map[string]string{"run_id": rep.RunID}
	gotTask := decode[map[string]any](t, agent.request(t, "POST", claim, run, nil, 200))
	if gotTask["id"] != task["id"] || gotTask["binding_identity"] != "100" {
		t.Fatal(gotTask)
	}
	agent.request(t, "PUT", "/agent/v1/power/"+task["id"], map[string]string{"run_id": rep.RunID, "status": "succeeded", "detail": "started"}, nil, 204)
	if decode[map[string]string](t, admin.request(t, "GET", url, nil, nil, 200))["status"] != "succeeded" {
		t.Fatal(task)
	}

	admin.request(t, "POST", path+"/power", request, nil, 202)
	rep.Instances[0].State = "ready"
	sync()
	agent.request(t, "POST", claim, run, nil, 204)
	rep.Ops = hostops.Info{}
	rep.Version = "old"
	if sync().Settings != nil || hosts().Name != "windows" {
		t.Fatal("legacy agent must retain alias and receive no settings")
	}
	blank := decode[map[string]string](t, admin.request(t, "POST", "/api/v1/admin/hosts", map[string]string{}, nil, 201))
	for _, h := range decode[[]host](t, admin.request(t, "GET", "/api/v1/admin/hosts", nil, nil, 200)) {
		if h.ID == blank["id"] && h.Name == "Windows-"+h.ID[:8] {
			return
		}
	}
	t.Fatal("missing fallback name")
}
