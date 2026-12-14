package collector

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestLocalDiscoveryRecoversAfterADBServerStops(t *testing.T) {
	t.Setenv("ADB_SERVER_SOCKET", "tcp:127.0.0.1:5037")
	dir := t.TempDir()
	tool := filepath.Join(dir, "mumu-tool")
	script := `#!/bin/sh
set -eu
cd "$(dirname "$0")"
case "$1" in
  info)
    printf '{"index":6,"created_timestamp":600,"name":"Test phone","is_process_started":true,"is_android_started":true,"adb_host_ip":"127.0.0.1","adb_port":20101}'
    ;;
  devices)
    if [ ! -f server ]; then
      printf 'server not running\n' >&2
      exit 1
    fi
    printf 'List of devices attached\nemulator-5566\toffline\n'
    if [ -f connected ]; then
      printf '127.0.0.1:20101\tdevice\n'
    elif [ ! -f disconnected ]; then
      printf '127.0.0.1:20101\toffline\n'
    fi
    ;;
  start-server)
    test -z "${ADB_SERVER_SOCKET:-}"
    touch server ;;
  disconnect)
    test "$2" = '127.0.0.1:20101'
    touch disconnected
    ;;
  connect)
    test "$2" = '127.0.0.1:20101'
    test -f disconnected
    touch connected
    ;;
  *) exit 2 ;;
esac
`
	if err := os.WriteFile(tool, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	agent, err := NewMuMu(Config{
		Mode: "local_mumu", ManagerPath: tool, ADBPath: tool, ADBStateDir: dir, AutoDiscover: true, ScrcpyServer: tool,
		LocalInstances: []LocalInstance{{ID: "win-6", Index: "6", CreatedTimestamp: "600"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
	defer cancel()
	if err := agent.Start(ctx); err != nil {
		t.Fatal(err)
	}
	defer agent.Close()
	agent.nextConnect["win-6"] = time.Now().Add(time.Minute)
	devices, err := agent.Discover(ctx)
	if err != nil || len(devices) != 1 || devices[0].State != "ready" || devices[0].ID != "win-6" {
		t.Fatalf("discovery did not recover the original MuMu instance: %+v, %v", devices, err)
	}
}
