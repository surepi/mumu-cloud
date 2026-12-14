package collector

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestMuMuPowerChecksIdentityAndConfirmsProcess(t *testing.T) {
	dir := t.TempDir()
	manager := filepath.Join(dir, "mumu-manager")
	script := `#!/bin/sh
set -eu
test "$2" = -v
test "$3" = 3
case "$1" in
  info)
    running=false
    pid=$(cat pid)
    if [ "$pid" != 0 ]; then running=true; fi
    printf '{"index":"3","created_timestamp":1000,"name":"试点","is_process_started":%s,"is_android_started":%s,"headless_pid":%s}' "$running" "$running" "$pid"
    ;;
  control)
    printf '%s\n' "$4" >> calls
    case "$4" in
      launch) printf '10\n' > pid ;;
      restart) printf '11\n' > pid ;;
      shutdown) printf '0\n' > pid ;;
      *) exit 2 ;;
    esac
    ;;
  *) exit 2 ;;
esac
`
	if err := os.WriteFile(manager, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "pid"), []byte("0\n"), 0600); err != nil {
		t.Fatal(err)
	}
	local := LocalInstance{ID: "win-3", Index: "3", CreatedTimestamp: "1000"}
	agent, err := NewMuMu(Config{Mode: "local_mumu", ADBPath: manager, ADBStateDir: dir,
		ManagerPath: manager, LocalInstances: []LocalInstance{local}})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	for _, action := range []string{"launch", "launch", "restart", "shutdown"} {
		if status, detail := agent.Power(ctx, local.ID, action); status != "succeeded" {
			t.Fatalf("%s: %s / %s", action, status, detail)
		}
	}
	local.CreatedTimestamp = "1001"
	agent.bindings[local.ID] = local
	if status, _ := agent.Power(ctx, local.ID, "launch"); status != "failed" {
		t.Fatal("recreated instance was not rejected")
	}
	if status, _ := agent.Power(ctx, local.ID, "delete"); status != "failed" {
		t.Fatal("unsupported command was not rejected")
	}
	data, err := os.ReadFile(filepath.Join(dir, "calls"))
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Fields(string(data)); strings.Join(got, ",") != "launch,restart,shutdown" {
		t.Fatalf("manager called with unexpected commands: %q", got)
	}
	if err := controlError([]byte(`{"3":{"error_code":-2}}`), "3"); err == nil {
		t.Fatal("MuMu error was ignored")
	}
}
