package platform

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/coder/websocket"
	"mumu-cloud/internal/hostops"
	"mumu-cloud/internal/video"
)

func TestTemplateReplacementAndExpiryAfterAgentReconnect(t *testing.T) {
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
	report := report{
		RunID: id(), Version: "test", Power: true, Video: true, Input: true, TenantPower: true, AutoShutdown: true,
		Bindings:  map[string]string{"old": "1000"},
		Ops:       hostops.Info{Power: true, Clipboard: true, Templates: []string{"clean"}, Metrics: &hostops.Metrics{DiskUsed: 90, DiskTotal: 100}},
		Instances: []reportedInstance{{Local: "old", Name: "Old", Index: "0", State: "ready"}},
	}
	sync := func() { agent.request(t, "POST", "/agent/v1/sync", report, nil, 200) }
	runData := func() map[string]string { return map[string]string{"run_id": report.RunID} }
	sync()
	hosts := decode[[]struct{ Ops hostops.Info }](t, admin.request(t, "GET", "/api/v1/admin/hosts", nil, nil, 200))
	if len(hosts) != 1 || hosts[0].Ops.Metrics == nil || hosts[0].Ops.Metrics.DiskUsed != 90 {
		t.Fatal("agent metrics were not displayed")
	}
	items := decode[rentalListing](t, admin.request(t, "GET", "/api/v1/instances", nil, nil, 200))
	old := items.Items[0].ID
	pool := "/api/v1/admin/rental-pool/" + old
	admin.request(t, "POST", pool+"/enroll", nil, nil, 204)
	admin.request(t, "POST", pool+"/confirm-cleanup", map[string]bool{"cleaned": true}, nil, 204)
	issue := func(device string) string {
		body := map[string]any{"instance_id": device, "tenant_id": tenant["id"], "ends_at": time.Now().Add(time.Minute)}
		return decode[map[string]any](t, admin.request(t, "POST", "/api/v1/admin/rentals", body, nil, 201))["id"].(string)
	}
	policy := "/api/v1/admin/hosts/" + host["id"] + "/recycle"
	enable := map[string]string{"template": "clean"}
	admin.request(t, "PUT", policy, enable, nil, 409)
	rental := issue(old)
	hostJobs := "/api/v1/admin/hosts/" + host["id"] + "/jobs"
	admin.request(t, "POST", hostJobs, map[string]string{"kind": "restart"}, nil, 409)
	tenantPower := "/api/v1/instances/" + old + "/power"
	view := decode[instance](t, renter.request(t, "GET", "/api/v1/instances/"+old, nil, nil, 200))
	if view.InputControl || view.PowerControl || view.Clipboard {
		t.Fatal("tenant control advertised")
	}
	if !items.Items[0].InputControl || !items.Items[0].PowerControl {
		t.Fatal("admin controls missing")
	}
	preview := decode[map[string]string](t, renter.request(t, "POST", "/api/v1/instances/"+old+"/previews", nil, nil, 201))
	path := "/api/v1/previews/" + preview["id"]
	for _, kind := range []string{"back", "home", "text", "tap", "swipe"} {
		renter.request(t, "POST", path+"/input", map[string]any{"kind": kind, "text": "test", "width": 64, "height": 64}, nil, 403)
	}
	renter.request(t, "POST", path+"/clipboard", map[string]string{"kind": "clipboard_get"}, nil, 403)
	renter.request(t, "POST", path+"/clipboard", map[string]string{"kind": "clipboard_set", "text": "no"}, nil, 403)
	permission := "/api/v1/admin/users/" + tenant["id"] + "/control"
	on := map[string]bool{"enabled": true}
	renter.request(t, "PUT", permission, on, nil, 403)
	admin.request(t, "PUT", permission, map[string]bool{}, nil, 422)
	admin.request(t, "PUT", permission, on, nil, 204)
	checkPermission := func(want bool) {
		listed := decode[rentalListing](t, renter.request(t, "GET", "/api/v1/instances", nil, nil, 200))
		if len(listed.Items) != 1 || listed.Items[0].InputControl != want || listed.Items[0].PowerControl || listed.Items[0].Clipboard != want {
			t.Fatal("tenant permission mismatch", listed.Items)
		}
	}
	checkPermission(true)
	renter.request(t, "POST", path+"/input", map[string]string{"kind": "clipboard_get", "clipboard_id": id()}, nil, 422)
	body := agent.request(t, "POST", "/agent/v1/sync", report, nil, 200)
	tasks := decode[struct{ Tasks []assignment }](t, body).Tasks
	if len(tasks) != 1 {
		t.Fatal(tasks)
	}
	dial := func(path string, c *http.Client, h http.Header) *websocket.Conn {
		conn, _, err := websocket.Dial(ctx, server.URL+path, &websocket.DialOptions{HTTPClient: c, HTTPHeader: h})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { conn.CloseNow() })
		return conn
	}
	browser := dial(path+"/video", renter.client, http.Header{"Origin": {server.URL}})
	publisher := dial("/agent/v1/instances/old/video", agent.client, http.Header{"Authorization": {"Bearer " + agent.token}, "X-Capture-Task": {tasks[0].ID}})
	input := map[string]string{"kind": "home"}
	renter.request(t, "POST", path+"/input", input, nil, 204)
	deadline, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	kind, raw, err := publisher.Read(deadline)
	if err != nil || kind != websocket.MessageText || decode[map[string]string](t, raw)["kind"] != "home" {
		t.Fatal("input not delivered", err)
	}
	renter.request(t, "POST", tenantPower, map[string]string{"action": "restart"}, nil, 403)
	for _, action := range []string{"clipboard_set", "clipboard_get", "revoke"} {
		payload := map[string]string{"kind": "clipboard_get"}
		want := 200
		if action == "clipboard_set" {
			payload = map[string]string{"kind": action, "text": "你好"}
			want = 204
		}
		if action == "revoke" {
			want = 403
		}
		data, _ := json.Marshal(payload)
		req, err := http.NewRequest("POST", server.URL+path+"/clipboard", bytes.NewReader(data))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-CSRF-Token", renter.csrf)
		responses := make(chan *http.Response, 1)
		go func() { resp, _ := renter.client.Do(req); responses <- resp }()
		kind, raw, err := publisher.Read(deadline)
		if err != nil || kind != websocket.MessageText {
			t.Fatal("no clipboard command", err)
		}
		cmd := decode[video.Input](t, raw)
		if !cmd.ClipboardRequest() || cmd.Kind != payload["kind"] || cmd.Text != payload["text"] {
			t.Fatal("invalid clipboard command")
		}
		if action == "revoke" {
			renter.request(t, "POST", path+"/clipboard", payload, nil, 429)
			admin.request(t, "PUT", permission, map[string]bool{"enabled": false}, nil, 204)
		}
		reply := video.ClipboardReply{ID: cmd.ClipboardID}
		if action != "clipboard_set" {
			reply.Text = "你好"
		}
		buf, _ := json.Marshal(reply)
		if err := publisher.Write(deadline, websocket.MessageText, buf); err != nil {
			t.Fatal(err)
		}
		resp := <-responses
		if resp == nil {
			t.Fatal("no response")
		}
		result, err := io.ReadAll(resp.Body)
		resp.Body.Close()
		if err != nil || resp.StatusCode != want || resp.Header.Get("Cache-Control") != "no-store" || bytes.Contains(result, []byte("你好")) != (want == 200) {
			t.Fatal("unexpected clipboard response", resp.StatusCode)
		}
	}
	checkPermission(false)
	renter.request(t, "POST", path+"/input", input, nil, 403)
	renter.request(t, "POST", path+"/clipboard", map[string]string{"kind": "clipboard_get"}, nil, 403)
	renter.request(t, "POST", path+"/clipboard", map[string]string{"kind": "clipboard_set", "text": "no"}, nil, 403)
	renter.request(t, "PUT", path, nil, nil, 204)
	packet := []byte{0x40, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 1, 5}
	if err := publisher.Write(deadline, websocket.MessageBinary, packet); err != nil {
		t.Fatal(err)
	}
	if _, raw, err := browser.Read(deadline); err != nil || !bytes.Equal(packet, raw) {
		t.Fatal("permission change interrupted viewing", err)
	}
	var count int
	if err := db.QueryRow(ctx, "SELECT count(*) FROM audit WHERE action LIKE 'tenant.control_%' AND target=$1", tenant["id"]).Scan(&count); err != nil || count != 2 {
		t.Fatal(count, err)
	}
	browser.CloseNow()
	publisher.CloseNow()
	renter.request(t, "DELETE", path, nil, nil, 204)
	adminPower := "/api/v1/admin/instances/" + old + "/power"
	for _, action := range []string{"launch", "restart", "shutdown"} {
		for _, url := range []string{tenantPower, adminPower} {
			renter.request(t, "POST", url, map[string]string{"action": action}, nil, 403)
		}
	}
	agent.request(t, "POST", "/agent/v1/power/claim", runData(), nil, 204)
	admin.request(t, "POST", adminPower, map[string]string{"action": "launch"}, nil, 202)
	task := decode[map[string]any](t, agent.request(t, "POST", "/agent/v1/power/claim", runData(), nil, 200))
	if task["action"] != "launch" || task["binding_identity"] != "1000" {
		t.Fatalf("unexpected admin power task: %+v", task)
	}
	finishPower := func(taskID string) {
		agent.request(t, "PUT", "/agent/v1/power/"+taskID, map[string]string{"run_id": report.RunID, "status": "succeeded"}, nil, 204)
	}
	finishPower(task["id"].(string))
	if _, err := db.Exec(ctx, `UPDATE rentals SET starts_at=now()-interval '2 minutes', ends_at=now()-interval '1 second'
		WHERE id=$1`, rental); err != nil {
		t.Fatal(err)
	}
	if err := app.expireRentals(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, `UPDATE hosts SET last_seen=now()-interval '1 minute' WHERE id=$1`, host["id"]); err != nil {
		t.Fatal(err)
	}
	if err := app.expirePowerTasks(ctx); err != nil {
		t.Fatal(err)
	}
	renter.request(t, "POST", tenantPower, map[string]string{"action": "launch"}, nil, 403)
	agent.request(t, "POST", "/agent/v1/power/claim", runData(), nil, 409)
	report.RunID = id()
	sync()
	task = decode[map[string]any](t, agent.request(t, "POST", "/agent/v1/power/claim", runData(), nil, 200))
	if task["id"] != rental || task["action"] != "shutdown" || task["binding_identity"] != "1000" {
		t.Fatalf("durable expiry task mismatch: %+v", task)
	}
	admin.request(t, "POST", pool+"/confirm-cleanup", map[string]bool{"cleaned": true}, nil, 409)
	finishPower(rental)
	agent.request(t, "POST", "/agent/v1/power/claim", runData(), nil, 204)

	report.Instances[0].State = "stopped"
	sync()
	admin.request(t, "POST", hostJobs, hostJobRequest{Kind: "provision", Template: "unknown", Replace: old}, nil, 409)
	admin.request(t, "POST", hostJobs, hostJobRequest{Kind: "provision", Template: "clean", Replace: old}, nil, 202)
	claim := decode[hostops.Task](t, agent.request(t, "POST", "/agent/v1/host-jobs/claim", runData(), nil, 200))
	if claim.ReplaceLocal != "old" || claim.ReplaceIdentity != "1000" || claim.Template != "clean" {
		t.Fatalf("unexpected rebuild job: %+v", claim)
	}
	receipt := hostops.Result{RunID: report.RunID, Status: "succeeded", Detail: "Android 已启动", Identity: "1001"}
	check := "/agent/v1/host-jobs/" + claim.ID
	agent.request(t, "PUT", check, receipt, nil, 409)
	newLocal := hostops.LocalID(claim.ID)
	report.Bindings[newLocal] = "1001"
	report.Instances = append(report.Instances, reportedInstance{Local: newLocal, Name: "New", Index: "1", State: "ready"})
	sync()
	for range 2 {
		agent.request(t, "PUT", check, receipt, nil, 204)
	}
	var oldState, newState, newID string
	if err := db.QueryRow(ctx, `SELECT state FROM rental_pool WHERE instance_id=$1`, old).Scan(&oldState); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRow(ctx, `SELECT p.state,i.id FROM rental_pool p JOIN instances i ON i.id=p.instance_id WHERE i.local_id=$1`,
		newLocal).Scan(&newState, &newID); err != nil {
		t.Fatal(err)
	}
	if oldState != "retired" || newState != "available" || newID == old {
		t.Fatalf("replacement failed to quarantine old instance: %s %s", oldState, newState)
	}
	newRental := issue(newID)
	admin.request(t, "POST", hostJobs, map[string]string{"kind": "shutdown"}, nil, 409)
	admin.request(t, "PUT", policy, enable, nil, 204)
	if _, err := db.Exec(ctx, `UPDATE rentals SET starts_at=now()-interval '1 hour', ends_at=now()-interval '1 second' WHERE id=$1`, newRental); err != nil {
		t.Fatal(err)
	}
	if err := app.expireRentals(ctx); err != nil {
		t.Fatal(err)
	}
	if err := app.expirePowerTasks(ctx); err != nil {
		t.Fatal(err)
	}
	agent.request(t, "POST", "/agent/v1/power/claim", runData(), nil, 200)
	finishPower(newRental)
	if err := app.queueRebuilds(ctx); err != nil {
		t.Fatal(err)
	}
	agent.request(t, "POST", "/agent/v1/host-jobs/claim", runData(), nil, 204)
	report.Instances[1].State = "stopped"
	sync()
	for range 2 {
		if err := app.queueRebuilds(ctx); err != nil {
			t.Fatal(err)
		}
	}
	auto := decode[hostops.Task](t, agent.request(t, "POST", "/agent/v1/host-jobs/claim", runData(), nil, 200))
	if auto.ReplaceLocal != newLocal || auto.Template != "clean" {
		t.Fatal(auto)
	}
	local := hostops.LocalID(auto.ID)
	report.Bindings[local] = "1002"
	report.Instances = append(report.Instances, reportedInstance{Local: local, Name: "Rebuilt", Index: "2", State: "unknown"})
	sync()
	receipt.Identity = "1002"
	agent.request(t, "PUT", "/agent/v1/host-jobs/"+auto.ID, receipt, nil, 409)
	report.Instances[2].State = "ready"
	sync()
	agent.request(t, "PUT", "/agent/v1/host-jobs/"+auto.ID, receipt, nil, 204)
	if err := app.queueRebuilds(ctx); err != nil {
		t.Fatal(err)
	}
	agent.request(t, "POST", "/agent/v1/host-jobs/claim", runData(), nil, 204)
	if err := db.QueryRow(ctx, `SELECT p.state FROM rental_pool p JOIN instances i ON i.id=p.instance_id WHERE i.local_id=$1`, local).Scan(&newState); err != nil || newState != "available" {
		t.Fatal(err, newState)
	}
	admin.request(t, "POST", hostJobs, map[string]string{"kind": "restart"}, nil, 202)
	restart := decode[hostops.Task](t, agent.request(t, "POST", "/agent/v1/host-jobs/claim", runData(), nil, 200))
	if restart.Kind != "restart" {
		t.Fatal("unexpected host command")
	}
	var inMaintenance bool
	if err := db.QueryRow(ctx, `SELECT maintenance_until>clock_timestamp() FROM hosts WHERE id=$1`, host["id"]).Scan(&inMaintenance); err != nil || !inMaintenance {
		t.Fatalf("host was not marked in maintenance: %v", err)
	}
	agent.request(t, "PUT", "/agent/v1/host-jobs/"+restart.ID,
		hostops.Result{RunID: report.RunID, Status: "succeeded"}, nil, 204)
}

func TestWakePacketUsesOnlyRegisteredTarget(t *testing.T) {
	db := isolatedDB(t)
	listener, err := net.ListenPacket("udp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	const password = "isolated-wake-password"
	if err := CreateAdmin(context.Background(), db, "operator", password); err != nil {
		t.Fatal(err)
	}
	web := os.Getenv("MUMU_TEST_WEB_ROOT")
	if web == "" {
		web = filepath.Join("..", "..", "..", "mumu_cloud", "static")
	}
	app := New(db, false)
	hostID := id()
	if _, err := db.Exec(context.Background(), `INSERT INTO hosts(id,name) VALUES($1,'wake-test')`, hostID); err != nil {
		t.Fatal(err)
	}
	mac := net.HardwareAddr{2, 0, 0, 0, 0, 1}
	app.wakeTargets = map[string]wakeTarget{hostID: {Address: listener.LocalAddr().String(), MAC: mac.String()}}
	handler, err := app.Handler(web)
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(handler)
	defer server.Close()
	admin := newTester(server.URL)
	admin.login(t, "operator", password)
	admin.request(t, "POST", "/api/v1/admin/hosts/"+hostID+"/wake", nil, nil, 204)
	buffer := make([]byte, 120)
	_ = listener.SetReadDeadline(time.Now().Add(time.Second))
	n, _, err := listener.ReadFrom(buffer)
	if err != nil || !bytes.Equal(buffer[:n], append(bytes.Repeat([]byte{0xff}, 6), bytes.Repeat(mac, 16)...)) {
		t.Fatalf("unexpected wake packet: %v", err)
	}
}
