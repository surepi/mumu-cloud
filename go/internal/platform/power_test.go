package platform

import (
	"context"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

func TestInstancePowerRequiresAdminAndCurrentAgentRun(t *testing.T) {
	db := isolatedDB(t)
	ctx := context.Background()
	const password = "isolated-power-password"
	if err := CreateAdmin(ctx, db, "operator", password); err != nil {
		t.Fatal(err)
	}
	app := New(db, false)
	web := os.Getenv("MUMU_TEST_WEB_ROOT")
	if web == "" {
		web = filepath.Join("..", "..", "..", "mumu_cloud", "static")
	}
	handler, err := app.Handler(web)
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(handler)
	defer server.Close()
	admin, viewer := newTester(server.URL), newTester(server.URL)
	admin.login(t, "operator", password)
	admin.request(t, "POST", "/api/v1/admin/users",
		map[string]string{"username": "power-viewer", "password": password, "role": "viewer"}, nil, 201)
	viewer.login(t, "power-viewer", password)
	makeHost := func(name string) *tester {
		host := decode[map[string]string](t, admin.request(t, "POST", "/api/v1/admin/hosts", map[string]string{"name": name}, nil, 201))
		agent := newTester(server.URL)
		agent.token = host["token"]
		return agent
	}
	agent := makeHost("owner")
	report := report{RunID: id(), Version: "test", Instances: []reportedInstance{
		{Local: "win-3", Index: "3", Name: "试点", State: "stopped"},
	}}
	sync := func() { agent.request(t, "POST", "/agent/v1/sync", report, nil, 200) }
	sync()
	ids := decode[struct{ Items []instance }](t, admin.request(t, "GET", "/api/v1/instances", nil, nil, 200))
	device := ids.Items[0].ID
	path := "/api/v1/admin/instances/" + device + "/power"
	start := map[string]string{"action": "launch"}
	admin.request(t, "POST", path, start, nil, 409)
	report.Power = true
	sync()
	viewer.request(t, "POST", path, start, nil, 403)
	admin.request(t, "POST", path, map[string]string{"action": "delete"}, nil, 422)
	queued := decode[map[string]string](t, admin.request(t, "POST", path, start, nil, 202))
	admin.request(t, "POST", path, start, nil, 409)

	other, otherRun := makeHost("other"), id()
	other.request(t, "POST", "/agent/v1/sync", map[string]any{
		"run_id": otherRun, "version": "test", "power_control": true, "instances": []reportedInstance{},
	}, nil, 200)
	claim := "/agent/v1/power/claim"
	other.request(t, "POST", claim, map[string]string{"run_id": otherRun}, nil, 204)
	agent.request(t, "POST", claim, map[string]string{"run_id": id()}, nil, 409)
	got := decode[map[string]any](t, agent.request(t, "POST", claim, map[string]string{"run_id": report.RunID}, nil, 200))
	if got["id"] != queued["id"] || got["action"] != "launch" || got["local_id"] != "win-3" {
		t.Fatalf("unexpected assignment: %+v", got)
	}
	agent.request(t, "POST", claim, map[string]string{"run_id": report.RunID}, nil, 204)
	receipt := "/agent/v1/power/" + queued["id"]
	other.request(t, "PUT", receipt, map[string]string{"run_id": otherRun, "status": "succeeded"}, nil, 404)
	result := map[string]string{"run_id": report.RunID, "status": "succeeded", "detail": "Android 已启动"}
	for range 2 {
		agent.request(t, "PUT", receipt, result, nil, 204)
	}
	actual := decode[instance](t, admin.request(t, "GET", "/api/v1/instances/"+device, nil, nil, 200))
	if !actual.PowerControl || actual.PowerStatus != "succeeded" || actual.PowerDetail != result["detail"] {
		t.Fatalf("invalid admin status: %+v", actual)
	}

	admin.request(t, "POST", path, map[string]string{"action": "shutdown"}, nil, 202)
	report.RunID = id()
	sync()
	agent.request(t, "POST", claim, map[string]string{"run_id": report.RunID}, nil, 204)
	if err := app.expirePowerTasks(ctx); err != nil {
		t.Fatal(err)
	}
	actual = decode[instance](t, admin.request(t, "GET", "/api/v1/instances/"+device, nil, nil, 200))
	if actual.PowerStatus != "failed" {
		t.Fatalf("stale queued task was not closed: %+v", actual)
	}
	var audited int
	if err := db.QueryRow(ctx, `SELECT count(*) FROM audit WHERE action='power.launch.succeeded'`).Scan(&audited); err != nil || audited != 1 {
		t.Fatalf("receipt retry audit count %d: %v", audited, err)
	}
}
