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

func TestCloneRequiresOriginalStoppedTemplate(t *testing.T) {
	dir := t.TempDir()
	manager := filepath.Join(dir, "manager")
	script := `#!/bin/sh
set -eu
case "$1" in
  info)
    if [ "$3" = all ]; then
      printf '[{"index":"0","created_timestamp":%s,"name":"Template","is_process_started":%s}' "$(cat stamp)" "$(cat live)"
      if [ -f cloned ]; then printf ',{"index":"2","created_timestamp":200,"name":"Clone","is_process_started":false}'; fi
      printf ']'
    else
      test "$3" = 2
      live=false
      if [ -f running ]; then live=true; fi
      printf '{"index":"2","created_timestamp":200,"name":"Clone","is_process_started":%s,"is_android_started":%s}' "$live" "$live"
    fi ;;
  clone) test "$*" = 'clone -v 0 -n 1'; test ! -f cloned; touch cloned ;;
  control) test "$*" = 'control -v 2 launch'; touch running ;;
  *) exit 2 ;;
esac
`
	write := func(name, content string) {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0700); err != nil {
			t.Fatal(err)
		}
	}
	write("manager", script)
	m, err := NewMuMu(Config{Mode: "local_mumu", AutoDiscover: true, ADBPath: manager, ManagerPath: manager, ADBStateDir: dir, LocalInstances: []LocalInstance{{ID: "win-0", Index: "0", CreatedTimestamp: "100"}}})
	if err != nil {
		t.Fatal(err)
	}
	job := hostops.Task{ID: strings.Repeat("b", 32), Template: "clone-0-100"}
	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
	defer cancel()
	write("stamp", "100")
	write("live", "true")
	if got := m.provision(ctx, job); got.Status != "failed" {
		t.Fatal(got)
	}
	write("live", "false")
	write("stamp", "101")
	if got := m.provision(ctx, job); got.Status != "failed" {
		t.Fatal(got)
	}
	write("stamp", "100")
	for range 2 {
		if got := m.provision(ctx, job); got.Status != "succeeded" || got.Identity != "200" {
			t.Fatal(got)
		}
	}
}
