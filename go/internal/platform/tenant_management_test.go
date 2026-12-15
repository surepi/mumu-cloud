package platform

import (
	"context"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestTenantDirectoryLifecycle(t *testing.T) {
	db := isolatedDB(t)
	ctx := context.Background()
	const pass = "isolated-password"
	if err := CreateAdmin(ctx, db, "operator", pass); err != nil {
		t.Fatal(err)
	}
	app := New(db, false)
	handler, err := app.Handler(filepath.Join("..", "..", "..", "mumu_cloud", "static"))
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(handler)
	defer srv.Close()
	admin, tenant := newTester(srv.URL), newTester(srv.URL)
	admin.login(t, "operator", pass)
	const root = "/api/v1/admin/tenants"
	body := map[string]any{"username": "renter", "password": pass, "nickname": "客户甲", "contact": "private-contact", "note": "private-note"}
	key := decode[map[string]string](t, admin.request(t, "POST", "/api/v1/admin/users", body, nil, 201))["id"]
	path := root + "/" + key
	userPath := "/api/v1/admin/users/" + key
	tenant.login(t, "renter", pass)
	tenant.request(t, "GET", root, nil, nil, 403)
	tenant.request(t, "DELETE", path, nil, nil, 403)
	tenant.request(t, "PUT", path, map[string]any{"username": "bad", "profile_version": 1}, nil, 403)
	admin.request(t, "DELETE", path, nil, map[string]string{"X-CSRF-Token": "invalid"}, 403)
	directory := func(q string, n int) string {
		t.Helper()
		raw := admin.request(t, "GET", root+q, nil, nil, 200)
		if d := decode[struct{ Total int }](t, raw); d.Total != n {
			t.Fatal(q, string(raw))
		}
		return string(raw)
	}
	if !strings.Contains(directory("?q=private-note&state=idle", 1), "客户甲") {
		t.Fatal("missing profile")
	}
	if _, err := db.Exec(ctx, `INSERT INTO hosts(id,name,token_hash,last_seen,discovery_ok) VALUES('host','office','hash',now(),true);
 INSERT INTO instances(id,host_id,local_id,name,vm_index,state,capture_state,last_seen) VALUES('phone','host','win-3','Main','3','ready','idle',now());
 INSERT INTO plans(id,name,days,cents,instructions) VALUES('p','plan',30,500,'test')`); err != nil {
		t.Fatal(err)
	}
	lease := issuePreviewLease(t, admin, "phone", key)
	admin.request(t, "DELETE", path, nil, nil, 409)
	directory("?state=leased&q=%233", 1)
	edit := map[string]any{"username": "operator", "profile_version": 1, "nickname": "客户乙", "contact": "private-contact", "note": "private-note"}
	admin.request(t, "PUT", path, edit, nil, 409)
	edit["username"] = "newname"
	admin.request(t, "PUT", path, edit, nil, 204)
	admin.request(t, "PUT", path, edit, nil, 409)
	tenant.request(t, "GET", "/api/v1/session", nil, nil, 401)
	tenant.login(t, "newname", pass)
	if labels, err := app.rentalNames(ctx, "host", time.Now()); err != nil || len(labels) != 1 || labels[0].Tenant != "newname" {
		t.Fatal(labels, err)
	}
	if raw := tenant.request(t, "GET", "/api/v1/rentals", nil, nil, 200); !strings.Contains(string(raw), lease) || strings.Contains(string(raw), "private-") {
		t.Fatal(string(raw))
	}
	admin.request(t, "POST", "/api/v1/rentals/"+lease+"/return", nil, nil, 204)
	if _, err := db.Exec(ctx, `INSERT INTO orders(id,tenant_id,plan_id,request_id) VALUES('pending',$1,'p','req')`, key); err != nil {
		t.Fatal(err)
	}
	admin.request(t, "DELETE", path, nil, nil, 409)
	if _, err := db.Exec(ctx, `UPDATE orders SET cancelled_at=now() WHERE id='pending'`); err != nil {
		t.Fatal(err)
	}
	admin.request(t, "PUT", userPath+"/control", map[string]bool{"enabled": true}, nil, 204)
	admin.request(t, "DELETE", path, nil, nil, 204)
	tenant.request(t, "GET", "/api/v1/session", nil, nil, 401)
	directory("", 0)
	directory("?state=deleted", 1)
	admin.request(t, "PUT", userPath+"/enabled", map[string]bool{"enabled": true}, nil, 404)
	admin.request(t, "PUT", userPath+"/control", map[string]bool{"enabled": true}, nil, 409)
	body["username"] = "newname"
	admin.request(t, "POST", "/api/v1/admin/users", body, nil, 409)
	admin.request(t, "POST", path+"/restore", nil, nil, 204)
	if strings.Contains(directory("?state=disabled", 1), `"tenant_control":true`) {
		t.Fatal("restored control")
	}
	if raw := admin.request(t, "GET", path, nil, nil, 200); !strings.Contains(string(raw), "pending") {
		t.Fatal("lost order history")
	}
	if raw := admin.request(t, "GET", "/api/v1/admin/audit", nil, nil, 200); strings.Contains(string(raw), "private-") || !strings.Contains(string(raw), "tenant.restored") {
		t.Fatal("audit")
	}
}
