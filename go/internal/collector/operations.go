package collector

import (
	"sync"
	"sync/atomic"
	"time"

	"mumu-cloud/internal/hostops"
)

const retryLimit = 3

type operations struct {
	settings atomic.Pointer[hostops.Settings]
	mu       sync.Mutex
	seq      int64
	events   []hostops.Event
	// Only accessed by the sequential discovery/heartbeat worker.
	awaitingSync   bool
	rejected       int64
	serverAttempts int
	serverNext     time.Time
	attempts       map[string]int
	paused         map[string]bool
	scanFailed     bool
}

func newOperations(parallel int) *operations {
	if parallel == 0 {
		parallel = 8
	}
	o := &operations{attempts: map[string]int{}}
	o.settings.Store(&hostops.Settings{Parallel: parallel, Size: 720, FPS: 24, Bitrate: 2000, Recovery: true})
	o.log("started", "")
	return o
}

func (o *operations) log(code, index string) {
	if o == nil {
		return
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	o.seq++
	e := hostops.Event{Seq: o.seq, At: time.Now().Unix(), Code: code, Index: index}
	if !e.Valid() {
		return
	}
	if len(o.events) == 32 {
		o.events = o.events[1:]
	}
	o.events = append(o.events, e)
}

func (o *operations) snapshot() []hostops.Event {
	o.mu.Lock()
	defer o.mu.Unlock()
	return append([]hostops.Event(nil), o.events...)
}

func (o *operations) ack(sent []hostops.Event) {
	if len(sent) == 0 {
		return
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	for len(o.events) > 0 && o.events[0].Seq <= sent[len(sent)-1].Seq {
		o.events = o.events[1:]
	}
}

func (o *operations) configure(p *hostops.Settings, paused []string) {
	o.awaitingSync = false
	o.paused = map[string]bool{}
	for _, local := range paused {
		o.paused[local] = true
	}
	if p == nil {
		return
	}
	if !p.Valid() {
		if p.Revision != o.rejected {
			o.log("settings_rejected", "")
		}
		o.rejected = p.Revision
		return
	}
	if *p != *o.settings.Load() {
		next := *p
		o.settings.Store(&next)
		o.serverAttempts = 0
		o.serverNext = time.Time{}
		clear(o.attempts)
		o.log("settings_applied", "")
	}
	o.rejected = 0
}

func (o *operations) serverRetry(devices []Device, now time.Time) bool {
	if o == nil {
		return true
	}
	if o.awaitingSync || !o.settings.Load().Recovery || o.serverAttempts >= retryLimit || now.Before(o.serverNext) {
		return false
	}
	for _, d := range devices {
		if d.Serial != "" && !o.paused[d.ID] {
			o.serverNext = now.Add(interval << o.serverAttempts)
			o.serverAttempts++
			o.log("adb_retry", "")
			return true
		}
	}
	return false
}

func (o *operations) checkDevice(d Device, state string) bool {
	if o == nil {
		return true
	}
	if d.Serial == "" || state == "device" {
		if d.Serial != "" && o.attempts[d.ID] > 0 {
			o.log("device_restored", d.Index)
		}
		delete(o.attempts, d.ID)
		return false
	}
	// The first connection is necessary even if automatic retries are disabled.
	return !o.awaitingSync && !o.paused[d.ID] && (o.attempts[d.ID] == 0 && state == "" || o.settings.Load().Recovery && o.attempts[d.ID] < retryLimit)
}
