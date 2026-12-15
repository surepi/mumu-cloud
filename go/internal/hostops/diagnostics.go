package hostops

import "unicode"

// Settings deliberately excludes credentials, command paths and access permissions.
type Settings struct {
	Revision int64 `json:"revision"`
	Parallel int   `json:"parallel"`
	Size     int   `json:"size"`
	FPS      int   `json:"fps"`
	Bitrate  int   `json:"kbps"`
	Recovery bool  `json:"recovery"`
}

func (p Settings) Valid() bool {
	return p.Revision >= 0 && p.Parallel >= 1 && p.Parallel <= 32 && p.Size >= 320 && p.Size <= 1920 && p.FPS >= 5 && p.FPS <= 60 && p.Bitrate >= 256 && p.Bitrate <= 12000
}

type Event struct {
	Seq   int64  `json:"seq"`
	At    int64  `json:"at"`
	Index string `json:"index,omitempty"`
	Code  string `json:"code"`
}

func (e Event) Valid() bool {
	if e.Seq <= 0 || e.At <= 0 || e.At > 253402300799 || len(e.Index) > 32 {
		return false
	}
	for _, c := range e.Index {
		if c < '0' || c > '9' {
			return false
		}
	}
	switch e.Code {
	case "rental_name_verified", "rental_name_failed", "started", "sync_failed", "sync_restored", "scan_failed", "scan_restored", "settings_applied", "settings_rejected", "adb_retry", "adb_limit", "adb_restored", "device_retry", "device_limit", "device_restored", "stream_start", "stream_ready", "stream_ended", "stream_error", "stream_limit", "stream_restored":
		return true
	}
	return false
}

// Hostnames are labels, never used for host authentication or routing.
func DeviceName(name string) string {
	if len(name) > 255 {
		return ""
	}
	for _, r := range name {
		if !unicode.IsLetter(r) && !unicode.IsDigit(r) && r != '-' && r != '_' && r != '.' {
			return ""
		}
	}
	return name
}
