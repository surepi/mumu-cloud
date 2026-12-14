package collector

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"mumu-cloud/internal/hostops"
)

func TestTemplateImportPersistsOneBinding(t *testing.T) {
	dir := t.TempDir()
	manager := filepath.Join(dir, "manager")
	template := filepath.Join(dir, "clean.mumudata")
	script := `#!/bin/sh
set -eu
case "$1" in
  info)
    if [ ! -f imported ]; then printf '[]'; exit; fi
    live=false
    if [ -f running ]; then live=true; fi
    printf '{"index":"2","created_timestamp":1000,"name":"Clean","is_process_started":%s,"is_android_started":%s}' "$live" "$live"
    ;;
  import)
    test "$2" = "-p"
    test "$3" = "$(pwd)/clean.mumudata"
    test "$4" = "-n"
    test "$5" = "1"
    test ! -f imported
    touch imported
    ;;
  control)
    test "$3" = "2"
    test "$4" = "launch"
    touch running
    ;;
  *) exit 2 ;;
esac
`
	if err := os.WriteFile(manager, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(template, []byte("test fixture"), 0600); err != nil {
		t.Fatal(err)
	}
	cfg := Config{Mode: "local_mumu", ADBPath: manager, ADBStateDir: dir, ManagerPath: manager,
		Templates: map[string]string{"clean": template}}
	agent, err := NewMuMu(cfg)
	if err != nil {
		t.Fatal(err)
	}
	job := hostops.Task{ID: strings.Repeat("a", 32), Template: "clean"}
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	if got := agent.provision(ctx, job); got.Status != "succeeded" || got.Identity != "1000" {
		t.Fatalf("template provision failed: %+v", got)
	}
	restarted, err := NewMuMu(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if err := restarted.loadManagedBindings(); err != nil {
		t.Fatal(err)
	}
	if got := restarted.provision(ctx, job); got.Status != "succeeded" || got.Identity != "1000" {
		t.Fatalf("replayed import did not reuse the saved binding: %+v", got)
	}
	if len(restarted.bindings) != 1 {
		t.Fatal("duplicate managed instance")
	}
}
