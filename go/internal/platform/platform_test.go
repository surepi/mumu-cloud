package platform

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"mumu-cloud/internal/store"
)

func TestSharedTaskAndExpiry(t *testing.T) {
	now := time.Now()
	r := newRuntime()
	user := user{ID: "viewer", session: "session", expires: now.Add(time.Hour)}
	a := r.open("device", user, now)
	b := r.open("device", user, now)
	first, ok := r.assign("device", "local", now)
	if !ok {
		t.Fatal("first viewer did not start capture")
	}
	r.close(a)
	second, ok := r.assign("device", "local", now.Add(time.Second))
	if !ok || first.ID != second.ID {
		t.Fatal("remaining viewer did not share capture")
	}
	r.close(b)
	if _, exists := r.assign("device", "local", now.Add(2*time.Second)); exists {
		t.Fatal("capture kept running")
	}
	r.open("device", user, now)
	r.prune(now.Add(previewTTL))
	if _, exists := r.assign("device", "local", now.Add(previewTTL)); exists {
		t.Fatal("expired viewer kept capture running")
	}
}

func TestLegacyArgon2id(t *testing.T) {
	const legacy = "$argon2id$v=19$m=65536,t=3,p=4$MDEyMzQ1Njc4OWFiY2RlZg$4Z34OJMmC5pai8SsJGiu9vnXEyInf4c1p3WIg1Bg6RU"
	if !checkPassword(legacy, "sqlite-test-password") || checkPassword(legacy, "wrong") {
		t.Fatal("legacy Argon2id compatibility failed")
	}
}

func isolatedDB(t *testing.T) *pgxpool.Pool {
	t.Helper()
	dsn := os.Getenv("MUMU_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("MUMU_TEST_DATABASE_URL 未设置")
	}
	ctx := context.Background()
	admin, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	schema := "test_" + id()
	safe := pgx.Identifier{schema}.Sanitize()
	if _, err := admin.Exec(ctx, "CREATE SCHEMA "+safe); err != nil {
		admin.Close()
		t.Fatal(err)
	}
	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		t.Fatal(err)
	}
	cfg.ConnConfig.RuntimeParams["search_path"] = schema
	db, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		db.Close()
		_, _ = admin.Exec(ctx, "DROP SCHEMA "+safe+" CASCADE")
		admin.Close()
	})
	if err := store.Migrate(ctx, db); err != nil {
		t.Fatal(err)
	}
	if err := store.Migrate(ctx, db); err != nil {
		t.Fatal("idempotent migration:", err)
	}
	return db
}

type tester struct {
	base   string
	client *http.Client
	csrf   string
	token  string
}

func newTester(base string) *tester {
	jar, _ := cookiejar.New(nil)
	return &tester{base: base, client: &http.Client{Jar: jar, Timeout: 10 * time.Second}}
}

func (c *tester) request(t *testing.T, method, path string, body any, headers map[string]string, status int) []byte {
	t.Helper()
	var data []byte
	if raw, ok := body.([]byte); ok {
		data = raw
	} else if body != nil {
		var err error
		data, err = json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
	}
	req, err := http.NewRequest(method, c.base+path, bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if c.csrf != "" {
		req.Header.Set("X-CSRF-Token", c.csrf)
	}
	if c.token != "" {
		req.Header.Set("Authorization", "Bearer "+c.token)
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	response, err := c.client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	result, err := io.ReadAll(response.Body)
	if err != nil {
		t.Fatal(err)
	}
	if response.StatusCode != status {
		t.Fatalf("%s %s = %d, wanted %d: %s", method, path, response.StatusCode, status, result)
	}
	return result
}

func decode[T any](t *testing.T, data []byte) T {
	t.Helper()
	var result T
	if err := json.Unmarshal(data, &result); err != nil {
		t.Fatal(err)
	}
	return result
}

func (c *tester) login(t *testing.T, username, password string) {
	data := c.request(t, "POST", "/api/v1/login", credentials{username, password}, nil, 200)
	c.csrf = decode[map[string]string](t, data)["csrf"]
	if c.csrf == "" {
		t.Fatal("missing CSRF token")
	}
}

func TestPostgreSQLMigrationAndPreview(t *testing.T) {
	db := isolatedDB(t)
	ctx := context.Background()
	password := HashPassword("migration-test-password")
	hostKey := token()
	imported := fmt.Sprintf(`{"version":1,"users":[
		{"id":"legacy-admin","username":"admin","role":"admin","enabled":true,"password_hash":%q},
		{"id":"legacy-viewer","username":"viewer","role":"viewer","enabled":true,"password_hash":%q}],
		"hosts":[{"id":"legacy-host","name":"Legacy","token_hash":%q}],
		"instances":[{"id":"legacy-device","host_id":"legacy-host","local_id":"vm0","name":"Existing","vm_index":"0","last_seen":1700000000}],
		"grants":[{"user_id":"legacy-viewer","instance_id":"legacy-device"}],
		"audit":[{"id":17,"occurred":1700000000,"actor":"admin","action":"grant.added","target":"legacy-viewer/legacy-device"}]}`, password, password, digest(hostKey))
	counts, err := store.Import(ctx, db, strings.NewReader(imported))
	if err != nil || counts["users"] != 2 || counts["audit"] != 1 {
		t.Fatalf("import: %v %v", counts, err)
	}
	if _, err := store.Import(ctx, db, strings.NewReader(imported)); err == nil {
		t.Fatal("overwrote populated PostgreSQL database")
	}
	_, file, _, _ := runtime.Caller(0)
	root := filepath.Join(filepath.Dir(file), "..", "..", "..", "mumu_cloud", "static")
	if value := os.Getenv("MUMU_TEST_WEB_ROOT"); value != "" {
		root = value
	}
	server := New(db, false)
	handler, err := server.Handler(root)
	if err != nil {
		t.Fatal(err)
	}
	httpServer := httptest.NewServer(handler)
	defer httpServer.Close()
	admin, viewer, anonymous, agent := newTester(httpServer.URL), newTester(httpServer.URL), newTester(httpServer.URL), newTester(httpServer.URL)
	agent.token = hostKey
	anonymous.request(t, "GET", "/", nil, nil, 200)
	anonymous.request(t, "GET", "/api/v1/instances", nil, nil, 401)
	admin.login(t, "admin", "migration-test-password")
	viewer.request(t, "POST", "/api/v1/login", credentials{"viewer", "migration-test-password"}, nil, 401)
	admin.request(t, "PUT", "/api/v1/admin/users/legacy-viewer/enabled", map[string]bool{"enabled": true}, nil, 204)
	viewer.login(t, "viewer", "migration-test-password")
	type listing struct {
		Items []instance `json:"items"`
		Total int        `json:"total"`
	}
	result := decode[listing](t, viewer.request(t, "GET", "/api/v1/instances", nil, nil, 200))
	if result.Total != 0 {
		t.Fatalf("retired grant gave access: %+v", result)
	}

	protocol := report{RunID: id(), Version: "test"}
	for i := 0; i < 7; i++ {
		protocol.Instances = append(protocol.Instances, reportedInstance{
			Local: fmt.Sprintf("vm%d", i), Name: "试点", Index: fmt.Sprint(i), State: "ready", Capture: "idle",
		})
	}
	send := func() []assignment {
		t.Helper()
		var result struct {
			Tasks []assignment `json:"tasks"`
		}
		result = decode[struct {
			Tasks []assignment `json:"tasks"`
		}](t, agent.request(t, "POST", "/agent/v1/sync", protocol, nil, 200))
		return result.Tasks
	}
	if len(send()) != 0 {
		t.Fatal("capture started with no viewers")
	}
	all := decode[listing](t, admin.request(t, "GET", "/api/v1/instances?state=ready&size=5&page=2", nil, nil, 200))
	if all.Total != 7 || len(all.Items) != 2 || all.Items[1].Index != "6" {
		t.Fatalf("dynamic seven/pagination: %+v", all)
	}
	viewer.request(t, "POST", "/api/v1/instances/"+all.Items[1].ID+"/previews", nil, nil, 404)
	lease := issuePreviewLease(t, admin, "legacy-device", "legacy-viewer")
	open := func() string {
		data := viewer.request(t, "POST", "/api/v1/instances/legacy-device/previews", nil, nil, 201)
		return "/api/v1/previews/" + decode[map[string]string](t, data)["id"]
	}
	a, b := open(), open()
	tasks := send()
	if len(tasks) != 1 || tasks[0].LocalID != "vm0" {
		t.Fatalf("shared assignments: %+v", tasks)
	}
	anonymous.request(t, "GET", a+"/frame", nil, nil, 401)
	admin.request(t, "GET", a+"/frame", nil, nil, 404)
	viewer.request(t, "GET", a+"/frame", nil, nil, 204)

	var frame bytes.Buffer
	img := image.NewRGBA(image.Rect(0, 0, 48, 80))
	img.SetRGBA(2, 4, color.RGBA{R: 250, A: 255})
	if err := jpeg.Encode(&frame, img, nil); err != nil {
		t.Fatal(err)
	}
	headers := map[string]string{"Content-Type": "image/jpeg", "X-Capture-Task": tasks[0].ID, "X-Frame-Sequence": "2"}
	agent.request(t, "PUT", "/agent/v1/instances/vm0/frame", []byte("bad"), headers, 415)
	agent.request(t, "PUT", "/agent/v1/instances/vm0/frame", frame.Bytes(), headers, 204)
	for _, path := range []string{a, b} {
		if got := viewer.request(t, "GET", path+"/frame", nil, nil, 200); !bytes.Equal(got, frame.Bytes()) {
			t.Fatal("frame not shared")
		}
	}
	headers["X-Frame-Sequence"] = "1"
	agent.request(t, "PUT", "/agent/v1/instances/vm0/frame", frame.Bytes(), headers, 409)
	viewer.request(t, "DELETE", a, nil, nil, 204)
	if result := send(); len(result) != 1 || result[0].ID != tasks[0].ID {
		t.Fatal("closed second viewer's task")
	}
	admin.request(t, "POST", "/api/v1/rentals/"+lease+"/return", nil, nil, 204)
	viewer.request(t, "GET", b+"/frame", nil, nil, 404)
	if len(send()) != 0 {
		t.Fatal("capture continued after lease termination")
	}
	admin.request(t, "DELETE", "/api/v1/admin/hosts/legacy-host/token", nil, nil, 204)
	agent.request(t, "POST", "/agent/v1/sync", protocol, nil, 401)
	var audits int
	if err := db.QueryRow(ctx, `SELECT count(*) FROM audit WHERE id>17`).Scan(&audits); err != nil || audits != 6 {
		t.Fatalf("audit sequence migration: %d %v", audits, err)
	}
}

func issuePreviewLease(t *testing.T, admin *tester, device, tenant string) string {
	t.Helper()
	pool := "/api/v1/admin/rental-pool/" + device
	admin.request(t, "POST", pool+"/enroll", nil, nil, 204)
	admin.request(t, "POST", pool+"/confirm-cleanup", map[string]bool{"cleaned": true}, nil, 204)
	return decode[map[string]any](t, admin.request(t, "POST", "/api/v1/admin/rentals", map[string]any{"instance_id": device, "tenant_id": tenant, "ends_at": time.Now().Add(time.Hour)}, nil, 201))["id"].(string)
}
