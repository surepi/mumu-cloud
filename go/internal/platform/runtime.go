package platform

import "time"

type preview struct {
	inputEpoch uint64
	instance   string
	session    string
	user       string
	expires    time.Time
}

type capture struct {
	id          string
	instance    string
	issuedUntil time.Time
	sequence    int64
	frame       []byte
	received    time.Time
	video       *videoRelay
}

type runtimeState struct {
	previews   map[string]preview
	viewers    map[string]map[string]bool
	captures   map[string]*capture
	videoHosts map[string]bool
}

type assignment struct {
	LocalID      string `json:"local_id"`
	ID           string `json:"id"`
	Milliseconds int64  `json:"ttl_ms"`
}

func newRuntime() runtimeState {
	return runtimeState{make(map[string]preview), make(map[string]map[string]bool), make(map[string]*capture), make(map[string]bool)}
}

func (r *runtimeState) open(instance string, user user, now time.Time) string {
	key := id()
	r.previews[key] = preview{instance: instance, session: user.session, user: user.ID, expires: minTime(now.Add(previewTTL), user.expires)}
	if r.viewers[instance] == nil {
		r.viewers[instance] = make(map[string]bool)
	}
	r.viewers[instance][key] = true
	return key
}

func (r *runtimeState) close(key string) {
	view, ok := r.previews[key]
	if !ok {
		return
	}
	delete(r.previews, key)
	active := r.viewers[view.instance]
	delete(active, key)
	if len(active) == 0 {
		delete(r.viewers, view.instance)
		delete(r.captures, view.instance)
	}
}

func (r *runtimeState) stop(predicate func(preview) bool) {
	for key, view := range r.previews {
		if predicate(view) {
			r.close(key)
		}
	}
}

func (r *runtimeState) limitRental(instance, tenant string, until time.Time) {
	var latest time.Time
	for key := range r.viewers[instance] {
		view := r.previews[key]
		if view.user == tenant && view.expires.After(until) {
			view.expires = until
			r.previews[key] = view
		}
		if view.expires.After(latest) {
			latest = view.expires
		}
	}
	if current := r.captures[instance]; current != nil && !latest.IsZero() {
		current.issuedUntil = minTime(current.issuedUntil, latest)
	}
}

func (r *runtimeState) prune(now time.Time) {
	r.stop(func(view preview) bool { return !view.expires.After(now) })
	for _, capture := range r.captures {
		if now.Sub(capture.received) >= frameTTL {
			capture.frame = nil
		}
	}
}

func (r *runtimeState) assign(instance, local string, now time.Time) (assignment, bool) {
	var expiration time.Time
	for key := range r.viewers[instance] {
		if view := r.previews[key]; view.expires.After(expiration) {
			expiration = view.expires
		}
	}
	expiration = minTime(expiration, now.Add(assignmentTTL))
	if !expiration.After(now) {
		return assignment{}, false
	}
	task := r.captures[instance]
	if task == nil {
		task = &capture{id: id(), instance: instance}
		r.captures[instance] = task
	}
	task.issuedUntil = expiration
	return assignment{local, task.id, expiration.Sub(now).Milliseconds()}, true
}

func minTime(a, b time.Time) time.Time {
	if a.Before(b) {
		return a
	}
	return b
}
