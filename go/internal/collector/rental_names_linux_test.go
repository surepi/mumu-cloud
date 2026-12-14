package collector

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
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
	if err := os.WriteFile(filepath.Join(dir, "title"), []byte(base+"\n"), 0600); err != nil {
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
	start := " 【租约 view3 01-13 10:00 到期】"
	newEnd := " 【租约 view3 01-14 12:00 到期】"
	expired := " 【租约 view3 01-14 12:00 已到期】"
	for _, suffix := range []string{start, start, newEnd, expired, ""} {
		if err := agent.updateRentalName(ctx, binding.ID, suffix); err != nil {
			t.Fatal(err)
		}
		found, err := agent.Discover(ctx)
		if err != nil || len(found) != 1 || found[0].Name != base || found[0].localTitle != base+suffix {
			t.Fatalf("unexpected original or actual name: %+v, %v", found, err)
		}
	}
	binding.CreatedTimestamp = "1001"
	agent.bindings[binding.ID] = binding
	if err := agent.updateRentalName(ctx, binding.ID, start); err == nil {
		t.Fatal("identity change should reject rename")
	}
	calls, err := os.ReadFile(filepath.Join(dir, "calls"))
	if err != nil {
		t.Fatal(err)
	}
	if want := base + start + "\n" + base + newEnd + "\n" + base + expired + "\n" + base + "\n"; string(calls) != want {
		t.Fatalf("unexpected rename commands: %s", calls)
	}
}
