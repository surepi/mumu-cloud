package platform

import (
	"context"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
)

func TestAccountSessionsPasswordAndAudit(t *testing.T) {
	db := isolatedDB(t)
	ctx := context.Background()
	const old = "old-test-password"
	const changed = "changed-test-password"
	const reset = "reset-test-password"
	if err := CreateAdmin(ctx, db, "operator", old); err != nil {
		t.Fatal(err)
	}
	app := New(db, false)
	handler, err := app.Handler(filepath.Join("..", "..", "..", "mumu_cloud", "static"))
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(handler)
	defer srv.Close()
	admin, a, b, other := newTester(srv.URL), newTester(srv.URL), newTester(srv.URL), newTester(srv.URL)
	admin.login(t, "operator", old)
	create := func(name string) string {
		return decode[map[string]string](t, admin.request(t, "POST", "/api/v1/admin/users", map[string]string{"username": name, "password": old, "role": "tenant"}, nil, 201))["id"]
	}
	key := create("renter")
	create("other")
	a.login(t, "renter", old)
	b.login(t, "renter", old)
	other.login(t, "other", old)
	const own = "/api/v1/account/"
	const sessions = own + "sessions"
	managed := "/api/v1/admin/users/" + key + "/"
	list := func(c *tester, path string) []sessionInfo {
		raw := c.request(t, "GET", path, nil, nil, 200)
		for _, secret := range []string{"csrf", "token_hash", c.csrf} {
			if strings.Contains(string(raw), secret) {
				t.Fatal("leaked credential")
			}
		}
		return decode[[]sessionInfo](t, raw)
	}
	devices := list(a, sessions)
	if len(devices) != 2 || !devices[0].Current || devices[1].Current || devices[0].Created == nil {
		t.Fatal(devices)
	}
	a.request(t, "GET", managed+"sessions", nil, nil, 403)
	a.request(t, "DELETE", sessions+"/"+devices[0].ID, nil, nil, 404)
	other.request(t, "DELETE", sessions+"/"+devices[1].ID, nil, nil, 404)
	a.request(t, "DELETE", sessions+"/others", nil, map[string]string{"X-CSRF-Token": "bad"}, 403)
	if _, err = db.Exec(ctx, `INSERT INTO hosts(id,name,token_hash,last_seen,discovery_ok) VALUES('host1','windows','hash',now(),true);
 INSERT INTO instances(id,host_id,local_id,name,vm_index,state,capture_state,last_seen) VALUES('phone','host1','win-1','Phone','1','ready','idle',now());
 INSERT INTO rental_pool(instance_id,state) VALUES('phone','available')`); err != nil {
		t.Fatal(err)
	}
	admin.request(t, "POST", "/api/v1/admin/rentals", map[string]any{"instance_id": "phone", "tenant_id": key, "ends_at": "2099-01-01T00:00:00Z"}, nil, 201)
	preview := func(c *tester) string {
		return decode[map[string]string](t, c.request(t, "POST", "/api/v1/instances/phone/previews", nil, nil, 201))["id"]
	}
	pa, pb := preview(a), preview(b)
	active := func(id string) bool { app.mu.Lock(); defer app.mu.Unlock(); _, ok := app.run.previews[id]; return ok }
	a.request(t, "DELETE", sessions+"/"+devices[1].ID, nil, nil, 204)
	if !active(pa) || active(pb) {
		t.Fatal("preview revocation scope")
	}
	b.request(t, "GET", "/api/v1/session", nil, nil, 401)
	b.login(t, "renter", old)
	a.request(t, "DELETE", sessions+"/others", nil, nil, 204)
	if len(list(a, sessions)) != 1 {
		t.Fatal("logout others")
	}
	b.login(t, "renter", old)
	body := map[string]string{"current_password": "wrong", "new_password": changed}
	a.request(t, "PUT", own+"password", body, nil, 403)
	a.request(t, "PUT", managed+"password", body, nil, 403)
	body["current_password"] = old
	a.request(t, "PUT", own+"password", body, nil, 204)
	if active(pa) {
		t.Fatal("preview survived password change")
	}
	for _, c := range []*tester{a, b} {
		c.request(t, "GET", "/api/v1/session", nil, nil, 401)
	}
	a.request(t, "POST", "/api/v1/login", credentials{"renter", old}, nil, 401)
	a.login(t, "renter", changed)
	admin.request(t, "DELETE", managed+"sessions/all", nil, nil, 204)
	a.request(t, "GET", "/api/v1/session", nil, nil, 401)
	a.login(t, "renter", changed)
	p := preview(a)
	admin.request(t, "PUT", managed+"password", map[string]string{"new_password": reset}, nil, 204)
	if active(p) || len(list(admin, managed+"sessions")) != 0 {
		t.Fatal("reset did not revoke")
	}
	a.login(t, "renter", reset)
	other.request(t, "GET", "/api/v1/session", nil, nil, 200)
	if _, err = db.Exec(ctx, `UPDATE hosts SET agent_info='{"device_name":"WIN-01"}' WHERE id='host1'`); err != nil {
		t.Fatal(err)
	}
	const log = "/api/v1/admin/audit"
	a.request(t, "GET", log, nil, nil, 403)
	admin.request(t, "GET", log+"?from=invalid", nil, nil, 422)
	auditPage := func(q string, total, n int) {
		raw := admin.request(t, "GET", log+q, nil, nil, 200)
		for _, secret := range []string{old, changed, reset, a.csrf} {
			if strings.Contains(string(raw), secret) {
				t.Fatal("secret in audit")
			}
		}
		d := decode[struct {
			Total int
			Items []map[string]any
		}](t, raw)
		if strings.Contains(q, "action=rental") && n > 0 && (len(d.Items) == 0 || d.Items[0]["hosts"] != "WIN-01" || d.Items[0]["devices"] != "WIN-01 / #1 Phone") {
			t.Fatal(q, d)
		}
		if d.Total != total || len(d.Items) != n {
			t.Fatal(q, d)
		}
	}
	auditPage("?actor=operator&action=rental&tenant=renter&host=windows&instance=1", 1, 1)
	auditPage("?action=rental&host=WIN-01", 1, 1)
	auditPage("?action=rental&host=host1", 1, 1)
	auditPage("?action=rental&host=WIN-02", 0, 0)
	auditPage("?action=password&tenant=renter&size=1&page=2", 2, 1)
	auditPage("?action=session.revoked&tenant=renter", 3, 3)
	auditPage("?action=password&tenant=other", 0, 0)
}
