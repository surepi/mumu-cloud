package collector

import (
	"context"
	"encoding/json"
	"fmt"
	"mumu-cloud/internal/hostops"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"
)

func TestRemoteSettingsAndRetryLimits(t *testing.T) {
	o := newOperations(0)
	before := *o.settings.Load()
	next := before
	next.Revision = 1
	next.FPS = 100
	o.configure(&next, nil)
	if o.rejected != 1 || *o.settings.Load() != before {
		t.Fatal("invalid config applied")
	}
	d := Device{ID: "one", Index: "1", Serial: "serial"}
	next.FPS = 30
	o.configure(&next, []string{"one"})
	now := time.Now()
	if o.serverRetry([]Device{d}, now) || o.checkDevice(d, "offline") {
		t.Fatal("maintenance retry")
	}
	o.configure(nil, nil)
	if o.rejected != 0 || *o.settings.Load() != next {
		t.Fatal("settings not applied")
	}
	for range retryLimit {
		if !o.serverRetry([]Device{d}, now) || o.serverRetry([]Device{d}, now) {
			t.Fatal("backoff failed")
		}
		now = now.Add(time.Minute)
	}
	if o.serverRetry([]Device{d}, now) {
		t.Fatal("no retry cap")
	}
	o.attempts[d.ID] = retryLimit
	if o.checkDevice(d, "offline") {
		t.Fatal("device retry cap")
	}
	o.checkDevice(d, "device")
	if !o.checkDevice(d, "offline") {
		t.Fatal("recovery did not reset limit")
	}
	next.Recovery = false
	o.configure(&next, nil)
	if o.checkDevice(d, "offline") || o.serverRetry([]Device{d}, now) {
		t.Fatal("recovery disabled")
	}
	for range 40 {
		o.log("stream_ready", "1")
	}
	events := o.snapshot()
	if len(events) != 32 {
		t.Fatal(len(events))
	}
	o.log("stream_ended", "1")
	o.log("sensitive data", "1")
	o.ack(events)
	if left := o.snapshot(); len(left) != 1 || left[0].Code != "stream_ended" {
		t.Fatal(left)
	}
}

func TestRunnerDeviceNameAndConfiguration(t *testing.T) {
	cfg := Config{Mode: "local_mumu", ADBPath: "/unused", ManagerPath: "/unused", ADBStateDir: t.TempDir(), Token: strings.Repeat("x", 40), AllowLocalHTTP: true}
	m, err := NewMuMu(cfg)
	if err != nil {
		t.Fatal(err)
	}
	name, err := os.Hostname()
	if err != nil {
		t.Fatal(err)
	}
	count := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var report struct {
			Info   hostops.Info    `json:"host_ops"`
			Events []hostops.Event `json:"events"`
		}
		if err := json.NewDecoder(r.Body).Decode(&report); err != nil {
			t.Error(err)
			return
		}
		if report.Info.DeviceName != hostops.DeviceName(name) || report.Info.Settings == nil {
			t.Error(report.Info)
			return
		}
		count++
		if count == 2 && (report.Info.Settings.Parallel != 4 || report.Info.Settings.Revision != 1) {
			t.Error("no applied receipt")
		}
		fmt.Fprint(w, `{"tasks":[],"settings":{"revision":1,"parallel":4,"size":960,"fps":30,"kbps":3000,"recovery":true}}`)
	}))
	defer srv.Close()
	cfg.ServerURL = srv.URL
	runner, err := NewRunner(cfg, m)
	if err != nil {
		t.Fatal(err)
	}
	runner.source = fakeSource{Device: Device{ID: "test", Index: "1", State: "ready"}}
	for range 2 {
		if err := runner.sync(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	if runner.parallel != 4 || m.ops.settings.Load().Size != 960 {
		t.Fatal("settings not applied")
	}
}
