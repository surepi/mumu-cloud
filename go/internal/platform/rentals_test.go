package platform

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"image"
	"image/jpeg"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"mumu-cloud/internal/rentalname"
)

type rentalListing struct {
	Items []instance `json:"items"`
	Total int        `json:"total"`
}

func TestRentalLifecycle(t *testing.T) {
	db := isolatedDB(t)
	ctx := context.Background()
	const password = "isolated-rental-password"
	if err := CreateAdmin(ctx, db, "operator", password); err != nil {
		t.Fatal(err)
	}

	s := New(db, false)
	web := os.Getenv("MUMU_TEST_WEB_ROOT")
	if web == "" {
		web = filepath.Join("..", "..", "..", "mumu_cloud", "static")
	}
	handler, err := s.Handler(web)
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(handler)
	defer server.Close()
	admin, oldViewer, tenantA, tenantB, agent := newTester(server.URL), newTester(server.URL), newTester(server.URL),
		newTester(server.URL), newTester(server.URL)
	admin.login(t, "operator", password)
	addUser := func(account *tester, name, role string) string {
		body := map[string]string{"username": name, "password": password, "role": role}
		data := decode[map[string]string](t, admin.request(t, "POST", "/api/v1/admin/users", body, nil, 201))
		account.login(t, name, password)
		if data["role"] != role {
			t.Fatalf("created wrong account type: %v", data)
		}
		return data["id"]
	}
	viewerID := addUser(oldViewer, "legacy", "viewer")
	tenantAID := addUser(tenantA, "renter-a", "tenant")
	tenantBID := addUser(tenantB, "renter-b", "tenant")
	host := decode[map[string]string](t, admin.request(t, "POST", "/api/v1/admin/hosts", map[string]string{"name": "test-host"}, nil, 201))
	agent.token = host["token"]
	report := report{RunID: id(), Version: "rental-test", Instances: []reportedInstance{
		{Local: "sandbox", Name: "Disposable", Index: "0", State: "ready"},
		{Local: "retained", Name: "Legacy", Index: "1", State: "ready"},
	}}
	report.Ops.DeviceName = "WIN-CARDS"
	heartbeat := func() []assignment {
		data := agent.request(t, "POST", "/agent/v1/sync", report, nil, 200)
		return decode[struct {
			Tasks []assignment `json:"tasks"`
		}](t, data).Tasks
	}
	assertName := func(state string) rentalname.Label {
		t.Helper()
		optedIn := report
		optedIn.RentalNames = true
		data := agent.request(t, "POST", "/agent/v1/sync", optedIn, nil, 200)
		result := decode[struct {
			Names []rentalname.Label `json:"rental_names"`
		}](t, data)
		for _, label := range result.Names {
			if label.LocalID != "sandbox" {
				continue
			}
			if label.State != state {
				t.Fatalf("expected rental name %q, got %+v", state, label)
			}
			return label
		}
		t.Fatal("missing rental name for bound instance")
		return rentalname.Label{}
	}
	list := func(account *tester) rentalListing {
		return decode[rentalListing](t, account.request(t, "GET", "/api/v1/instances", nil, nil, 200))
	}
	heartbeat()
	devices := list(admin)
	if devices.Total != 2 || devices.Items[0].Index != "0" {
		t.Fatalf("bad fixture: %+v", devices)
	}
	testDevice, legacyDevice := devices.Items[0].ID, devices.Items[1].ID
	grant := "/api/v1/admin/users/" + viewerID + "/grants/"
	admin.request(t, "PUT", grant+testDevice, nil, nil, 204)
	admin.request(t, "PUT", grant+legacyDevice, nil, nil, 204)
	if got := list(tenantA).Total; got != 0 {
		t.Fatalf("unassigned tenant has %d devices", got)
	}
	preview := func(account *tester, device string) string {
		data := account.request(t, "POST", "/api/v1/instances/"+device+"/previews", nil, nil, 201)
		return "/api/v1/previews/" + decode[map[string]string](t, data)["id"]
	}
	legacyPreview := preview(oldViewer, testDevice)
	heartbeat()
	pool := "/api/v1/admin/rental-pool/" + testDevice
	tenantA.request(t, "POST", pool+"/enroll", nil, nil, 403)
	admin.request(t, "POST", pool+"/enroll", nil, nil, 204)
	admin.request(t, "POST", pool+"/enroll", nil, nil, 204)
	oldViewer.request(t, "GET", legacyPreview+"/frame", nil, nil, 404)
	if got := list(oldViewer); got.Total != 1 || got.Items[0].ID != legacyDevice {
		t.Fatalf("viewer scope: %+v", got)
	}
	admin.request(t, "PUT", grant+testDevice, nil, nil, 409)
	if len(heartbeat()) != 0 {
		t.Fatal("enrolled instance kept previous capture")
	}

	rentalBody := func(tenant string, duration time.Duration) map[string]any {
		return map[string]any{"instance_id": testDevice, "tenant_id": tenant, "ends_at": time.Now().Add(duration).UTC()}
	}
	admin.request(t, "POST", "/api/v1/admin/rentals", rentalBody(tenantAID, time.Minute), nil, 409)
	tenantA.request(t, "POST", pool+"/confirm-cleanup", map[string]bool{"cleaned": true}, nil, 403)
	admin.request(t, "POST", pool+"/confirm-cleanup", map[string]bool{"cleaned": false}, nil, 422)
	report.Instances[0].State = "stopped"
	heartbeat()
	admin.request(t, "POST", pool+"/confirm-cleanup", map[string]bool{"cleaned": true}, nil, 409)
	report.Instances[0].State = "ready"
	heartbeat()
	cleanup := func() { admin.request(t, "POST", pool+"/confirm-cleanup", map[string]bool{"cleaned": true}, nil, 204) }
	assertName("cleaning")
	cleanup()
	assertName("available")

	type attempt struct {
		tenant string
		status int
		rental string
		err    error
	}
	outcomes := make(chan attempt, 2)
	for _, tenant := range []string{tenantAID, tenantBID} {
		go func() {
			result := attempt{tenant: tenant}
			defer func() { outcomes <- result }()
			body, _ := json.Marshal(rentalBody(tenant, time.Minute))
			request, err := http.NewRequest("POST", server.URL+"/api/v1/admin/rentals", bytes.NewReader(body))
			if err != nil {
				result.err = err
				return
			}
			request.Header.Set("Content-Type", "application/json")
			request.Header.Set("X-CSRF-Token", admin.csrf)
			resp, err := admin.client.Do(request)
			if err != nil {
				result.err = err
				return
			}
			defer resp.Body.Close()
			result.status = resp.StatusCode
			if resp.StatusCode == 201 {
				var data map[string]any
				result.err = json.NewDecoder(resp.Body).Decode(&data)
				result.rental, _ = data["id"].(string)
			}
		}()
	}
	winner := attempt{}
	conflicts := 0
	for range 2 {
		result := <-outcomes
		if result.err != nil {
			t.Fatal(result.err)
		}
		switch result.status {
		case 201:
			if winner.rental != "" {
				t.Fatal("two simultaneous leases succeeded")
			}
			winner = result
		case 409:
			conflicts++
		default:
			t.Fatalf("issue returned %d", result.status)
		}
	}
	if winner.rental == "" || conflicts != 1 {
		t.Fatal("expected one effective lease")
	}
	renter, nonOwner, successor := tenantA, tenantB, tenantBID
	if winner.tenant == tenantBID {
		renter, nonOwner, successor = tenantB, tenantA, tenantAID
	}
	if _, err := db.Exec(ctx, `INSERT INTO rentals(id,instance_id,tenant_id,starts_at,ends_at)
		VALUES($1,$2,$3,now(),now()+interval '1 minute')`, id(), testDevice, successor); err == nil {
		t.Fatal("PostgreSQL allowed overlapping active rentals")
	}
	if got := list(renter); got.Total != 1 || got.Items[0].ID != testDevice {
		t.Fatalf("renter scope: %+v", got)
	}
	card := list(admin).Items[0]
	if card.HostName != "WIN-CARDS" || card.Rental == nil || card.Rental.State != "leased" || card.Rental.Tenant == nil || card.Rental.EndsAt == nil || card.Rental.ReminderDays != 1 || card.Rental.Expired {
		t.Fatalf("admin card: %+v / %+v", card, card.Rental)
	}
	if got := list(renter).Items[0]; got.Rental != nil || got.HostName != "" {
		t.Fatalf("tenant received admin card metadata: %+v", got)
	}
	if got := list(oldViewer).Items[0]; got.Rental != nil || got.HostName == "WIN-CARDS" {
		t.Fatalf("viewer received admin card metadata: %+v", got)
	}
	if list(nonOwner).Total != 0 {
		t.Fatal("unassigned tenant saw a rented instance")
	}
	nonOwner.request(t, "POST", "/api/v1/instances/"+testDevice+"/previews", nil, nil, 404)
	nonOwner.request(t, "POST", "/api/v1/rentals/"+winner.rental+"/return", nil, nil, 404)

	oldPath := preview(renter, testDevice)
	assigned := heartbeat()
	if len(assigned) != 1 || assigned[0].LocalID != "sandbox" {
		t.Fatalf("unexpected task: %v", assigned)
	}
	var imageFrame bytes.Buffer
	if err := jpeg.Encode(&imageFrame, image.NewRGBA(image.Rect(0, 0, 16, 24)), nil); err != nil {
		t.Fatal(err)
	}
	upload := func(task assignment, seq int, status int) {
		headers := map[string]string{"Content-Type": "image/jpeg", "X-Capture-Task": task.ID, "X-Frame-Sequence": strconv.Itoa(seq)}
		agent.request(t, "PUT", "/agent/v1/instances/sandbox/frame", imageFrame.Bytes(), headers, status)
	}
	upload(assigned[0], 1, 204)
	renter.request(t, "GET", oldPath+"/frame", nil, nil, 200)

	edit := "/api/v1/admin/rentals/" + winner.rental + "/ends-at"
	shorter := time.Now().UTC().Add(10 * time.Second).Truncate(time.Microsecond)
	editBody := func(end time.Time) map[string]time.Time { return map[string]time.Time{"ends_at": end} }
	renter.request(t, "PUT", edit, editBody(shorter), nil, 403)
	admin.request(t, "PUT", edit, editBody(time.Now().Add(-time.Second)), nil, 422)
	admin.request(t, "PUT", edit, editBody(shorter), nil, 204)
	admin.request(t, "PUT", edit, editBody(shorter), nil, 204)
	s.mu.Lock()
	viewEnd := s.run.previews[oldPath[len("/api/v1/previews/"):]].expires
	taskEnd := s.run.captures[testDevice].issuedUntil
	s.mu.Unlock()
	if !viewEnd.Equal(shorter) || taskEnd.After(shorter) {
		t.Fatalf("shortening did not bound active preview and task: %s %s", viewEnd, taskEnd)
	}
	extended := time.Now().UTC().Add(2 * time.Minute).Truncate(time.Microsecond)
	admin.request(t, "PUT", edit, editBody(extended), nil, 204)
	if label := assertName("leased"); label.EndsAt == nil || !label.EndsAt.Equal(extended) || label.Tenant == "" {
		t.Fatalf("renewal was not reflected in rental name: %+v", label)
	}
	newDates := decode[[]rental](t, renter.request(t, "GET", "/api/v1/rentals", nil, nil, 200))
	if len(newDates) != 1 || newDates[0].ID != winner.rental || !newDates[0].EndsAt.Equal(extended) {
		t.Fatalf("tenant did not see the updated lease: %+v", newDates)
	}
	renter.request(t, "PUT", oldPath, nil, nil, 204)
	if tasks := heartbeat(); len(tasks) != 1 || tasks[0].ID != assigned[0].ID {
		t.Fatal("changing the end time replaced a live capture")
	}
	renter.request(t, "GET", oldPath+"/frame", nil, nil, 200)
	var changes int
	if err := db.QueryRow(ctx, `SELECT count(*) FROM audit WHERE action='rental.expiry_changed' AND target=$1`, winner.rental).Scan(&changes); err != nil || changes != 2 {
		t.Fatalf("deadline audit: %d %v", changes, err)
	}

	if _, err := db.Exec(ctx, `UPDATE rentals SET starts_at=now()-interval '2 minutes',ends_at=now()-interval '1 second'
		WHERE id=$1`, winner.rental); err != nil {
		t.Fatal(err)
	}
	// Access must fail immediately, before the periodic expiry worker updates status.
	assertName("expired")
	admin.request(t, "PUT", edit, editBody(extended), nil, 409)
	renter.request(t, "GET", oldPath+"/frame", nil, nil, 404)
	renter.request(t, "PUT", oldPath, nil, nil, 404)
	if list(renter).Total != 0 {
		t.Fatal("expired tenant still saw the device")
	}
	if err := s.expireRentals(ctx); err != nil {
		t.Fatal(err)
	}
	if err := s.expireRentals(ctx); err != nil {
		t.Fatal(err)
	}
	var state string
	if err := db.QueryRow(ctx, `SELECT status FROM rentals WHERE id=$1`, winner.rental).Scan(&state); err != nil || state != "expired" {
		t.Fatalf("automatic expiry: %q %v", state, err)
	}
	assertName("expired")
	if r := list(admin).Items[0].Rental; r == nil || r.State != "cleaning" || !r.Expired || r.Tenant != nil {
		t.Fatalf("missing expiry while cleaning: %+v", r)
	}
	upload(assigned[0], 2, 409)
	admin.request(t, "POST", "/api/v1/admin/rentals", rentalBody(successor, time.Minute), nil, 409)
	cleanup()
	assertName("available")
	if r := list(admin).Items[0].Rental; r == nil || r.State != "available" || r.EndsAt != nil || r.Expired {
		t.Fatalf("old lease retained after cleanup: %+v", r)
	}

	next := decode[map[string]any](t, admin.request(t, "POST", "/api/v1/admin/rentals", rentalBody(successor, 12*time.Second), nil, 201))
	path := preview(nonOwner, testDevice)
	end, err := time.Parse(time.RFC3339Nano, next["ends_at"].(string))
	if err != nil {
		t.Fatal(err)
	}
	s.mu.Lock()
	view := s.run.previews[path[len("/api/v1/previews/"):]]
	s.mu.Unlock()
	if !view.expires.Equal(end) {
		t.Fatalf("preview expiry exceeds rental: %s != %s", view.expires, end)
	}
	latest := heartbeat()
	if len(latest) != 1 || latest[0].ID == assigned[0].ID {
		t.Fatal("new tenant reused prior task")
	}
	nonOwner.request(t, "GET", path+"/frame", nil, nil, 204)
	upload(latest[0], 1, 204)
	nonOwner.request(t, "GET", path+"/frame", nil, nil, 200)
	returnURL := fmt.Sprintf("/api/v1/rentals/%s/return", next["id"])
	nonOwner.request(t, "POST", returnURL, nil, nil, 204)
	nonOwner.request(t, "POST", returnURL, nil, nil, 204)
	admin.request(t, "PUT", "/api/v1/admin/rentals/"+next["id"].(string)+"/ends-at", editBody(extended), nil, 409)
	nonOwner.request(t, "GET", path+"/frame", nil, nil, 404)
	if len(heartbeat()) != 0 {
		t.Fatal("returned rental continued assigning captures")
	}
	upload(latest[0], 2, 409)
	admin.request(t, "POST", "/api/v1/admin/rentals", rentalBody(tenantAID, time.Minute), nil, 409)
}

func TestLeaseFrameExpiresWithRental(t *testing.T) {
	now := time.Now()
	end := now.Add(3 * time.Second)
	state := newRuntime()
	key := state.open("test", previewLimit(user{ID: "tenant", session: "test", expires: now.Add(time.Hour)}, &end), now)
	if !state.previews[key].expires.Equal(end) {
		t.Fatal("lease end did not bound preview")
	}
	task, ok := state.assign("test", "local", now)
	if !ok || task.Milliseconds != 3000 {
		t.Fatalf("assignment exceeds lease end: %+v", task)
	}
}
