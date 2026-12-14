package collector

import (
	"path/filepath"
	"testing"

	"mumu-cloud/internal/hostops"
)

func TestMuMuDiscoveryPreservesBindingsAndSeparatesRecreatedInstances(t *testing.T) {
	dir := t.TempDir()
	cfg := Config{
		Mode: "local_mumu", ADBPath: filepath.Join(dir, "adb"), ManagerPath: filepath.Join(dir, "manager"),
		ADBStateDir: dir, AutoDiscover: true,
		LocalInstances: []LocalInstance{{ID: "win-0", Index: "0", CreatedTimestamp: "100"}},
	}
	m, err := NewMuMu(cfg)
	if err != nil {
		t.Fatal(err)
	}
	items := []MuMuInstance{
		{Index: "0", CreatedTimestamp: "100", Name: "Existing", State: "ready"},
		{Index: "6", CreatedTimestamp: "600", Name: "New", State: "stopped"},
	}
	if onlyBound := m.inventoryDevices(items, false); len(onlyBound) != 1 || onlyBound[0].ID != "win-0" {
		t.Fatalf("registered a new instance while discovery was paused: %+v", onlyBound)
	}
	autoID := hostops.DiscoveredID("6", "600")
	found := m.inventoryDevices(items, true)
	if len(found) != 2 || found[0].ID != autoID || !found[0].autoDiscovered || found[1].ID != "win-0" || found[1].autoDiscovered {
		t.Fatalf("wrong instance bindings: %+v", found)
	}
	if binding, ok := m.lookupBinding(autoID); !ok || binding.CreatedTimestamp != "600" {
		t.Fatalf("new instance is not usable by the agent: %+v", binding)
	}
	if duringImport := m.inventoryDevices(items, false); len(duringImport) != 2 || duringImport[0].ID != autoID {
		t.Fatalf("lost an existing instance during template import: %+v", duringImport)
	}
	restarted, err := NewMuMu(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if afterRestart := restarted.inventoryDevices(items, true); len(afterRestart) != 2 || afterRestart[0].ID != autoID {
		t.Fatalf("restart changed instance identity: %+v", afterRestart)
	}
	items[0].CreatedTimestamp = "101"
	items[1].CreatedTimestamp = "601"
	found = m.inventoryDevices(items, true)
	if len(found) != 2 || found[0].ID != hostops.DiscoveredID("0", "101") || found[1].ID != hostops.DiscoveredID("6", "601") {
		t.Fatalf("recreated instances used old IDs: %+v", found)
	}
	if _, ok := m.lookupBinding(autoID); ok {
		t.Fatal("the deleted 6 remains addressable")
	}
	if binding, _ := m.lookupBinding("win-0"); binding.CreatedTimestamp != "100" {
		t.Fatalf("the original explicit binding was overwritten: %+v", binding)
	}
}

func TestMuMuInfoRequiresVerifiedLocalEndpoint(t *testing.T) {
	raw := []byte(`{
		"3":{"index":"3","created_timestamp":1721180910349678,"name":"三号","is_process_started":true,"is_android_started":true,"adb_host_ip":"127.0.0.1","adb_port":16480},
		"8":{"index":8,"created_timestamp":"1721180910349734","name":"八号","is_process_started":false},
		"11":{"index":11,"created_timestamp":1721180910349796,"name":"十一号","is_process_started":true,"is_android_started":true,"adb_host_ip":"10.12.12.25","adb_port":16736}
	}`)
	found, err := parseMuMuInfo(raw)
	if err != nil {
		t.Fatal(err)
	}
	if len(found) != 3 || found[0].CreatedTimestamp != "1721180910349678" || found[0].Serial != "127.0.0.1:16480" ||
		found[1].State != "stopped" || found[2].State != "unknown" || found[2].Serial != "" {
		t.Fatalf("unexpected inventory: %+v", found)
	}
}

func TestMuMuInfoQuarantinesDuplicateEndpoints(t *testing.T) {
	raw := []byte(`{"instances":[
		{"index":"0","created_timestamp":100,"name":"0","is_process_started":true,"is_android_started":true,"adb_host_ip":"localhost","adb_port":16480},
		{"index":"1","created_timestamp":101,"name":"1","is_process_started":true,"is_android_started":true,"adb_host_ip":"127.0.0.1","adb_port":16480}
	]}`)
	found, err := parseMuMuInfo(raw)
	if err != nil {
		t.Fatal(err)
	}
	for _, item := range found {
		if item.State != "unknown" || item.Serial != "" {
			t.Fatalf("ambiguous endpoint was exposed: %+v", item)
		}
	}
	if _, err := parseMuMuInfo([]byte(`{"error_code":2,"instances":[]}`)); err == nil {
		t.Fatal("MuMu error was accepted as an empty inventory")
	}
}
