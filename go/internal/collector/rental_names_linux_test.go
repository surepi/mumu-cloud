package collector

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"mumu-cloud/internal/rentalname"
)

func TestMuMuRentalRenameUpdatesAndRestoresBoundInstance(t *testing.T) {
	dir := t.TempDir()
	manager := filepath.Join(dir, "mumu-manager")
	script := `#!/bin/sh
set -eu
test "$2" = -v
case "$1" in
  info)
    test "$3" = 3 || test "$3" = all
    printf '{"index":"3","created_timestamp":1000,"name":"%s","is_process_started":false}' "$(cat title)"
    ;;
  rename)
    test "$3" = 3
    test "$4" = -n
    printf '%s\n' "$5" > title
    printf '%s\n' "$5" >> calls
    ;;
  *) exit 2 ;;
esac
`
	if err := os.WriteFile(manager, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	base := "MuMu 测试机"
	if err := os.WriteFile(filepath.Join(dir, "title"), []byte(base+" 【租约 view3 01-13 10:00 到期】\n"), 0600); err != nil {
		t.Fatal(err)
	}
	binding := LocalInstance{ID: "win-3", Index: "3", CreatedTimestamp: "1000"}
	agent, err := NewMuMu(Config{Mode: "local_mumu", ADBPath: manager, ADBStateDir: dir,
		ManagerPath: manager, LocalInstances: []LocalInstance{binding}})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	start := "【01-13 10:00到期 view3】"
	newEnd := "【01-14 12:00到期 view3】"
	expired := "【01-14 12:00已到期 view3】"
	for i, prefix := range []string{start, start, newEnd, expired, ""} {
		if changed, err := agent.updateRentalName(ctx, binding.ID, prefix); err != nil || changed != (i != 1) {
			t.Fatalf("step %d changed=%v err=%v", i, changed, err)
		}
		want := base
		if prefix != "" {
			want = prefix + " · " + base
		}
		found, err := agent.Discover(ctx)
		if err != nil || len(found) != 1 || found[0].Name != base || found[0].localTitle != want {
			t.Fatalf("unexpected original or actual name: %+v, %v", found, err)
		}
	}
	binding.CreatedTimestamp = "1001"
	agent.bindings[binding.ID] = binding
	if _, err := agent.updateRentalName(ctx, binding.ID, start); err == nil {
		t.Fatal("identity change should reject rename")
	}
	calls, err := os.ReadFile(filepath.Join(dir, "calls"))
	if err != nil {
		t.Fatal(err)
	}
	if want := start + " · " + base + "\n" + newEnd + " · " + base + "\n" + expired + " · " + base + "\n" + base + "\n"; string(calls) != want {
		t.Fatalf("unexpected rename commands: %s", calls)
	}
}

type fakeRenamer struct{}

func (fakeRenamer) updateRentalName(_ context.Context, localID, prefix string) (bool, error) {
	if localID == "fail" {
		return false, os.ErrPermission
	}
	return localID != "stale", nil
}
func TestRenameFeedback(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	r := &Runner{ops: newOperations(1), mumuNames: fakeRenamer{}, nameUpdates: make(chan rentalNameBatch, 1)}
	found := []Device{{ID: "stale", Index: "3", localTitle: "MuMu安卓设备-3"}, {ID: "ok", Index: "0", localTitle: "MuMu安卓设备"}, {ID: "fail", Index: "1", localTitle: "MuMu安卓设备-1"}, {ID: "same", Index: "2", localTitle: "【待清理】#2"}}
	labels := []rentalname.Label{{LocalID: "stale", State: "available"}, {LocalID: "ok", State: "template"}, {LocalID: "fail", State: "cleaning"}, {LocalID: "same", State: "cleaning"}}
	r.queueRentalNames(found, labels, true, time.Now().Add(5*time.Second))
	if len((<-r.nameUpdates).changes) != 3 {
		t.Fatal("unchanged instance queued")
	}
	go r.runRentalNames(ctx)
	r.queueRentalNames(found, labels, true, time.Now().Add(5*time.Second))
	for deadline := time.Now().Add(3 * time.Second); time.Now().Before(deadline); time.Sleep(time.Millisecond) {
		events := r.ops.snapshot()
		if len(events) == 3 {
			if events[1].Code != "rental_name_verified" || events[1].Index != "0" || events[2].Code != "rental_name_failed" || events[2].Index != "1" {
				t.Fatal(events)
			}
			return
		}
	}
	t.Fatal("missing rename feedback")
}
