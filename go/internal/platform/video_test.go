package platform

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"mumu-cloud/internal/video"
)

func TestVideoRelaySharesOneStreamAndDropsSlowViewer(t *testing.T) {
	relay := videoRelay{subscribers: make(map[string]chan []byte)}
	slow := make(chan []byte, 1)
	fast := make(chan []byte, 4)
	relay.subscribers["slow"], relay.subscribers["fast"] = slow, fast
	relay.publish([]byte{video.ConfigFlag})
	relay.publish([]byte{video.KeyFlag})
	relay.publish([]byte{0})
	for _, flag := range []byte{video.ConfigFlag, video.KeyFlag, 0} {
		if packet := <-fast; packet[0] != flag {
			t.Fatalf("first byte %x, expected %x", packet[0], flag)
		}
	}
	<-slow
	if _, ok := <-slow; ok || relay.subscribers["slow"] != nil || len(relay.replay) != 2 {
		t.Fatal("slow subscriber held up the relay or joined replay was lost")
	}
}

func TestVideoViewerInvalidatedAtLeaseEndOrRevocation(t *testing.T) {
	now := time.Now()
	server := Server{run: newRuntime()}
	tenant := user{ID: "viewer", session: "session", expires: now.Add(time.Hour)}
	a := server.run.open("device", tenant, now)
	b := server.run.open("device", tenant, now)
	assignment, _ := server.run.assign("device", "local", now)
	task := server.run.captures["device"]
	subA, subB := make(chan []byte), make(chan []byte)
	task.video = &videoRelay{subscribers: map[string]chan []byte{a: subA, b: subB}}
	if task.id != assignment.ID || server.validVideoViewer(a, task, subA).IsZero() {
		t.Fatal("authorized preview could not view video")
	}
	server.run.close(a)
	if !server.validVideoViewer(a, task, subA).IsZero() || server.validVideoViewer(b, task, subB).IsZero() {
		t.Fatal("closing one preview did not stop only that viewer")
	}
	server.run.limitRental("device", "viewer", now.Add(-time.Second))
	if !server.validVideoViewer(b, task, subB).IsZero() {
		t.Fatal("video continued after lease deadline")
	}
	server.run.close(b)
	if server.run.captures["device"] != nil {
		t.Fatal("capture survived the last viewer")
	}
}

func TestVideoWebSocketRelayAndRevocation(t *testing.T) {
	db := isolatedDB(t)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	const password = "isolated-video-password"
	if err := CreateAdmin(ctx, db, "operator", password); err != nil {
		t.Fatal(err)
	}
	web := os.Getenv("MUMU_TEST_WEB_ROOT")
	if web == "" {
		web = filepath.Join("..", "..", "..", "mumu_cloud", "static")
	}
	handler, err := New(db, false).Handler(web)
	if err != nil {
		t.Fatal(err)
	}
	httpServer := httptest.NewServer(handler)
	defer httpServer.Close()
	admin, viewer, agent := newTester(httpServer.URL), newTester(httpServer.URL), newTester(httpServer.URL)
	admin.login(t, "operator", password)
	host := decode[map[string]string](t, admin.request(t, "POST", "/api/v1/admin/hosts", map[string]string{"name": "pilot"}, nil, 201))
	agent.token = host["token"]
	account := decode[map[string]string](t, admin.request(t, "POST", "/api/v1/admin/users",
		map[string]string{"username": "viewer", "password": password, "role": "viewer"}, nil, 201))
	viewer.login(t, "viewer", password)
	admin.request(t, "PUT", "/api/v1/admin/users/"+account["id"]+"/control", map[string]bool{"enabled": true}, nil, 409)
	report := report{RunID: id(), Version: "test", Video: true, Input: true, Instances: []reportedInstance{
		{Local: "vm", Name: "pilot", Index: "3", State: "ready"},
	}}
	report.Ops.Shortcuts = true
	report.Ops.Clipboard = true
	sync := func() []assignment {
		body := agent.request(t, "POST", "/agent/v1/sync", report, nil, 200)
		return decode[struct{ Tasks []assignment }](t, body).Tasks
	}
	if len(sync()) != 0 {
		t.Fatal("video assigned with no viewers")
	}
	devices := decode[struct{ Items []instance }](t, admin.request(t, "GET", "/api/v1/instances", nil, nil, 200))
	if !devices.Items[0].Shortcuts || !devices.Items[0].Clipboard {
		t.Fatal("missing shortcut capability")
	}
	device := devices.Items[0].ID
	grant := "/api/v1/admin/users/" + account["id"] + "/grants/" + device
	admin.request(t, "PUT", grant, nil, nil, 204)
	open := func() string {
		response := decode[map[string]string](t, viewer.request(t, "POST", "/api/v1/instances/"+device+"/previews", nil, nil, 201))
		if response["mode"] != "video" {
			t.Fatalf("unexpected preview mode %s", response["mode"])
		}
		return "/api/v1/previews/" + response["id"]
	}
	a, b := open(), open()
	assigned := sync()
	if len(assigned) != 1 {
		t.Fatalf("two viewers should have one assignment: %+v", assigned)
	}
	const closed = "read tcp 127.0.0.1:123->127.0.0.1:456: use of closed network connection"
	report.Instances[0].Capture, report.Instances[0].Fault = "error", closed
	sync()
	checkFault := func(want bool) {
		t.Helper()
		var active bool
		if err := db.QueryRow(ctx, "SELECT fault_kind='capture' AND recovered_at IS NULL FROM instances WHERE id=$1", device).Scan(&active); err != nil || active != want {
			t.Fatal(active, want, err)
		}
	}
	checkFault(true)
	report.Instances[0].Capture, report.Instances[0].Fault = "idle", ""
	sync()
	checkFault(true)
	admin.request(t, "GET", a+"/video", nil, nil, 404)
	dial := func(path string, client *http.Client, headers http.Header) *websocket.Conn {
		t.Helper()
		conn, _, err := websocket.Dial(ctx, httpServer.URL+path, &websocket.DialOptions{HTTPClient: client, HTTPHeader: headers})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = conn.CloseNow() })
		return conn
	}
	browserHeader := http.Header{"Origin": {httpServer.URL}}
	first, second := dial(a+"/video", viewer.client, browserHeader), dial(b+"/video", viewer.client, browserHeader)
	publisher := dial("/agent/v1/instances/vm/video", agent.client, http.Header{
		"Authorization": {"Bearer " + agent.token}, "X-Capture-Task": {assigned[0].ID},
	})
	packet := []byte{video.KeyFlag, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 1, 5}
	if err := publisher.Write(ctx, websocket.MessageBinary, packet); err != nil {
		t.Fatal(err)
	}
	for _, conn := range []*websocket.Conn{first, second} {
		kind, got, err := conn.Read(ctx)
		if err != nil || kind != websocket.MessageBinary || !bytes.Equal(got, packet) {
			t.Fatalf("unexpected video message: %v %v %v", kind, got, err)
		}
	}
	input := video.Input{Kind: "tap", Width: 64, Height: 64, X: 5, Y: 8}
	viewer.request(t, "POST", a+"/input", input, nil, 403)
	adminPreview := decode[map[string]string](t, admin.request(t, "POST", "/api/v1/instances/"+device+"/previews", nil, nil, 201))
	controlPath := "/api/v1/previews/" + adminPreview["id"]
	control := dial(controlPath+"/video", admin.client, browserHeader)
	defer control.CloseNow()
	admin.request(t, "POST", controlPath+"/input", input, nil, 204)
	typ, command, err := publisher.Read(ctx)
	if err != nil || typ != websocket.MessageText || decode[video.Input](t, command) != input {
		t.Fatalf("unexpected control message: %v %v %v", typ, command, err)
	}
	for _, op := range []video.Input{{Kind: "long_press", Width: 64, Height: 64, X: 5, Y: 8}, {Kind: "recents"}, {Kind: "volume_up"}, {Kind: "volume_down"}, {Kind: "rotate"}} {
		viewer.request(t, "POST", a+"/input", op, nil, 403)
		admin.request(t, "POST", controlPath+"/input", op, nil, 204)
		kind, raw, err := publisher.Read(ctx)
		if err != nil || kind != websocket.MessageText || decode[video.Input](t, raw) != op {
			t.Fatal(op, err)
		}
	}
	admin.request(t, "POST", controlPath+"/input", video.Input{Kind: "long_press", Width: 64, Height: 64, X: 64}, nil, 422)
	clipPath := controlPath + "/clipboard"
	viewer.request(t, "POST", a+"/clipboard", map[string]string{"kind": "clipboard_get"}, nil, 403)
	admin.request(t, "POST", clipPath, map[string]string{"kind": "clipboard_set", "text": strings.Repeat("x", video.ClipboardLimit+1)}, nil, 422)
	const value = "多行文本\n📱"
	for _, action := range []string{"clipboard_set", "clipboard_get"} {
		req := map[string]string{"kind": action}
		status := 200
		if action == "clipboard_set" {
			req["text"] = value
			status = 204
		}
		done := make(chan error, 1)
		go func() {
			typ, raw, e := publisher.Read(ctx)
			if e != nil {
				done <- e
				return
			}
			var input video.Input
			if typ != websocket.MessageText || json.Unmarshal(raw, &input) != nil || !input.ClipboardRequest() || input.Kind != action || input.Text != req["text"] {
				done <- fmt.Errorf("invalid clipboard request")
				return
			}
			for _, key := range []string{id(), input.ClipboardID} {
				result := video.ClipboardReply{ID: key}
				if action == "clipboard_get" {
					result.Text = value
				}
				if key != input.ClipboardID {
					result.Error = "busy"
				}
				reply, _ := json.Marshal(result)
				if err := publisher.Write(ctx, websocket.MessageText, reply); err != nil {
					done <- err
					return
				}
			}
			done <- nil
		}()
		response := admin.request(t, "POST", clipPath, req, nil, status)
		if err := <-done; err != nil {
			t.Fatal(err)
		}
		if status == 200 && decode[map[string]string](t, response)["text"] != value {
			t.Fatal("clipboard response mismatch")
		}
	}
	if err := publisher.Write(ctx, websocket.MessageBinary, packet); err != nil {
		t.Fatal(err)
	}
	for _, sub := range []*websocket.Conn{first, second} {
		typ, raw, err := sub.Read(ctx)
		if err != nil || typ != websocket.MessageBinary || !bytes.Equal(raw, packet) {
			t.Fatal("unexpected data on shared video", err)
		}
	}
	checkFault(false)
	admin.request(t, "DELETE", controlPath, nil, nil, 204)
	admin.request(t, "POST", controlPath+"/input", input, nil, 404)
	admin.request(t, "POST", clipPath, map[string]string{"kind": "clipboard_get"}, nil, 404)
	viewer.request(t, "DELETE", a, nil, nil, 204)
	if result := sync(); len(result) != 1 || result[0].ID != assigned[0].ID {
		t.Fatal("closing first viewer reset the shared stream")
	}
	admin.request(t, "DELETE", grant, nil, nil, 204)
	read, done := context.WithTimeout(ctx, 3*time.Second)
	defer done()
	if _, _, err := second.Read(read); err == nil || read.Err() != nil {
		t.Fatalf("revoked video connection was not stopped: %v", err)
	}
	if _, _, err := publisher.Read(read); websocket.CloseStatus(err) != websocket.StatusNormalClosure {
		t.Fatal("publisher close", err)
	}
	report.Instances[0].Capture, report.Instances[0].Fault = "error", closed
	if len(sync()) != 0 {
		t.Fatal("video still assigned after revocation")
	}
	checkFault(false)
	report.Instances[0].Fault = "encoder failed"
	sync()
	checkFault(true)
}
