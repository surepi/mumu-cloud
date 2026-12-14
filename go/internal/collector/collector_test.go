package collector

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestRemoteKeepsIdentityAcrossPortChange(t *testing.T) {
	cfg := Config{Mode: "remote_adb", ADBPath: "adb", ADBStateDir: t.TempDir(), RemoteHost: "10.12.12.25",
		RemoteInstances: []RemoteInstance{{ID: "win-3", Index: "3", Name: "known", Port: 16480}}}
	a, err := NewADB(cfg)
	if err != nil {
		t.Fatal(err)
	}
	cfg.RemoteInstances[0].Port = 16481
	b, err := NewADB(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if a.devicesByConfig[0].ID != b.devicesByConfig[0].ID || b.devicesByConfig[0].Serial != "10.12.12.25:16481" {
		t.Fatal("remote member lost identity")
	}
}

func TestRemoteDoesNotDerivePredictedPorts(t *testing.T) {
	cfg := Config{Mode: "remote_adb", ADBPath: "adb", ADBStateDir: t.TempDir(), RemoteHost: "10.12.12.25",
		RemoteInstances: []RemoteInstance{{ID: "win-3", Index: "3", Name: "known", Port: 16480}}}
	adb, err := NewADB(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if len(adb.devicesByConfig) != 1 || adb.devicesByConfig[0].Serial != "10.12.12.25:16480" {
		t.Fatal(adb.devicesByConfig)
	}
	cfg.RemoteInstances = append(cfg.RemoteInstances, RemoteInstance{ID: "bad", Index: "6", Name: "prediction"})
	if _, err := NewADB(cfg); err == nil {
		t.Fatal("auto-derived an unconfigured port")
	}
}

type fakeSource struct {
	Device
	captured chan string
}

func (s fakeSource) Discover(context.Context) ([]Device, error) { return []Device{s.Device}, nil }
func (s fakeSource) Screenshot(_ context.Context, device Device) ([]byte, error) {
	s.captured <- device.ID
	return []byte("test-frame"), nil
}

func TestCollectorDoesNotCaptureWithoutTask(t *testing.T) {
	source := fakeSource{Device{ID: "win-3", Index: "3", Name: "known", State: "ready", Serial: "10.12.12.25:16480"}, make(chan string, 8)}
	gotUpload := make(chan string, 4)
	issues := make(chan bool, 4)
	mux := http.NewServeMux()
	mux.HandleFunc("POST /agent/v1/sync", func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		select {
		case yes := <-issues:
			if yes {
				fmt.Fprint(w, `{"tasks":[{"local_id":"win-3","id":"0123456789abcdef0123456789abcdef","ttl_ms":10000}]}`)
				return
			}
		default:
		}
		fmt.Fprint(w, `{"tasks":[]}`)
	})
	mux.HandleFunc("PUT /agent/v1/instances/win-3/frame", func(w http.ResponseWriter, r *http.Request) {
		gotUpload <- r.Header.Get("X-Frame-Sequence")
		w.WriteHeader(204)
	})
	server := httptest.NewServer(mux)
	defer server.Close()
	runner, err := NewRunner(Config{ServerURL: server.URL, AllowLocalHTTP: true, Token: strings.Repeat("A", 43)}, source)
	if err != nil {
		t.Fatal(err)
	}
	results := make(chan outcome, 1)
	ctx := context.Background()
	if err := runner.sync(ctx); err != nil {
		t.Fatal(err)
	}
	runner.schedule(ctx, results, time.Now())
	if active := len(runner.active); active != 0 {
		t.Fatal("capturing without a viewer")
	}
	issues <- true
	if err := runner.sync(ctx); err != nil {
		t.Fatal(err)
	}
	runner.schedule(ctx, results, time.Now())
	runner.workers.Wait()
	receipt := <-results
	runner.finish(receipt)
	if receipt.err != nil {
		t.Fatal(receipt.err)
	}
	if len(source.captured) != 1 || <-gotUpload != "1" {
		t.Fatal("unexpected capture count or sequence")
	}
	if err := runner.sync(ctx); err != nil {
		t.Fatal(err)
	}
	runner.schedule(ctx, results, time.Now().Add(time.Second))
	if len(runner.active) != 0 {
		t.Fatal("last viewer left but more work was scheduled")
	}
}
