package collector

import "testing"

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
