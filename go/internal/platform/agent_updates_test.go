package platform

import (
	"context"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

func TestAgentUpdateWaitsForIdleHost(t *testing.T) {
	db := isolatedDB(t)
	ctx := context.Background()
	const password = "isolated-update-password"
	if err := CreateAdmin(ctx, db, "operator", password); err != nil {
		t.Fatal(err)
	}
	app := New(db, false)
	releases := t.TempDir()
	if err := app.ConfigureAgentReleases(releases); err != nil {
		t.Fatal(err)
	}
	handler, err := app.Handler(filepath.Join("..", "..", "..", "mumu_cloud", "static"))
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(handler)
	defer server.Close()
	admin, agent := newTester(server.URL), newTester(server.URL)
	admin.login(t, "operator", password)
	host := decode[map[string]string](t, admin.request(t, "POST", "/api/v1/admin/hosts", map[string]string{"name": "update-host"}, nil, 201))
	agent.token = host["token"]
	const prefix = "/agent/v1/updates/"
	admin.request(t, "GET", prefix+"release", nil, nil, 401)
	agent.request(t, "GET", prefix+"release", nil, nil, 204)
	if err := os.WriteFile(filepath.Join(releases, "release.json"), []byte("{}"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(releases, "go-0.6.1.exe"), []byte("test binary"), 0600); err != nil {
		t.Fatal(err)
	}
	agent.request(t, "GET", prefix+"release", nil, nil, 200)
	if got := string(agent.request(t, "GET", prefix+"binary/go-0.6.1", nil, nil, 200)); got != "test binary" {
		t.Fatalf("got %q for update binary", got)
	}
	agent.request(t, "GET", prefix+"binary/release.json", nil, nil, 404)

	heartbeat := report{
		RunID: id(), Version: "go-0.6.0", Power: true,
		Instances: []reportedInstance{{Local: "win-6", Index: "6", Name: "Test phone", State: "ready"}},
	}
	agent.request(t, "POST", "/agent/v1/sync", heartbeat, nil, 200)
	listing := decode[rentalListing](t, admin.request(t, "GET", "/api/v1/instances", nil, nil, 200))
	device := listing.Items[0].ID
	previews := "/api/v1/instances/" + device + "/previews"
	preview := decode[map[string]string](t, admin.request(t, "POST", previews, nil, nil, 201))
	upgrade := map[string]string{"current": heartbeat.Version, "target": "go-0.6.1"}
	agent.request(t, "POST", prefix+"claim", upgrade, nil, 409)
	admin.request(t, "DELETE", "/api/v1/previews/"+preview["id"], nil, nil, 204)

	task := decode[map[string]string](t, admin.request(t, "POST", "/api/v1/admin/instances/"+device+"/power",
		map[string]string{"action": "launch"}, nil, 202))
	agent.request(t, "POST", prefix+"claim", upgrade, nil, 409)
	agent.request(t, "POST", "/agent/v1/power/claim", map[string]string{"run_id": heartbeat.RunID}, nil, 200)
	agent.request(t, "PUT", "/agent/v1/power/"+task["id"], map[string]string{
		"run_id": heartbeat.RunID, "status": "succeeded", "detail": "fixture",
	}, nil, 204)
	claim := decode[struct {
		ID    string `json:"id"`
		RunID string `json:"run_id"`
	}](t, agent.request(t, "POST", prefix+"claim", upgrade, nil, 200))
	if claim.RunID != heartbeat.RunID {
		t.Fatalf("reservation does not identify the previous Agent: %+v", claim)
	}
	admin.request(t, "POST", previews, nil, nil, 409)
	admin.request(t, "POST", "/api/v1/admin/instances/"+device+"/power", map[string]string{"action": "launch"}, nil, 409)
	agent.request(t, "POST", "/agent/v1/power/claim", map[string]string{"run_id": heartbeat.RunID}, nil, 204)
	agent.request(t, "DELETE", prefix+"claim/"+id(), nil, nil, 204)
	admin.request(t, "POST", previews, nil, nil, 409)

	heartbeat.Version, heartbeat.RunID = "go-0.6.1", id()
	agent.request(t, "POST", "/agent/v1/sync", heartbeat, nil, 200)
	status := decode[struct {
		Online  bool   `json:"online"`
		Version string `json:"version"`
		RunID   string `json:"run_id"`
	}](t, agent.request(t, "GET", prefix+"status", nil, nil, 200))
	if !status.Online || status.Version != heartbeat.Version || status.RunID != heartbeat.RunID {
		t.Fatalf("unexpected new Agent status: %+v", status)
	}
	agent.request(t, "DELETE", prefix+"claim/"+claim.ID, nil, nil, 204)
	admin.request(t, "POST", previews, nil, nil, 201)
}
