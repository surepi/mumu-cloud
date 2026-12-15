package hostops

type Info struct {
	Clipboard    bool      `json:"clipboard,omitempty"`
	Shortcuts    bool      `json:"shortcuts,omitempty"`
	DeviceName   string    `json:"device_name,omitempty"`
	Settings     *Settings `json:"settings,omitempty"`
	Rejected     int64     `json:"rejected,omitempty"`
	Power        bool      `json:"power,omitempty"`
	AutoDiscover bool      `json:"auto_discover,omitempty"`
	Templates    []string  `json:"templates,omitempty"`
	Metrics      *Metrics  `json:"metrics,omitempty"`
}

type Metrics struct {
	CPU         *int   `json:"cpu_percent,omitempty"`
	MemoryUsed  uint64 `json:"memory_used"`
	MemoryTotal uint64 `json:"memory_total"`
	DiskUsed    uint64 `json:"disk_used"`
	DiskTotal   uint64 `json:"disk_total"`
}

type Task struct {
	ID              string `json:"id"`
	Kind            string `json:"kind"`
	Template        string `json:"template,omitempty"`
	ReplaceLocal    string `json:"replace_local,omitempty"`
	ReplaceIdentity string `json:"replace_identity,omitempty"`
	TTL             int64  `json:"ttl_ms"`
}

type Result struct {
	RunID    string `json:"run_id"`
	Status   string `json:"status"`
	Detail   string `json:"detail"`
	Identity string `json:"binding_identity,omitempty"`
}

func LocalID(job string) string { return "managed-" + job }

func DiscoveredID(index, timestamp string) string { return "discovered-" + index + "-" + timestamp }
