package platform

import (
	"context"
	"encoding/json"
	"net/http"
	"time"

	"mumu-cloud/internal/video"
)

// Only the originating HTTP request can receive the reply. It never goes
// through the video replay buffer or any subscriber channel.
type clipboardCall struct {
	revoked     bool
	id, preview string
	sub         chan []byte
	ctx         context.Context
	reply       chan video.ClipboardReply
}

func (s *Server) receiveClipboard(task *capture, packet []byte) {
	var result video.ClipboardReply
	if len(packet) > video.ClipboardEnvelope || json.Unmarshal(packet, &result) != nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	call := task.video.pending
	if call == nil || call.revoked || call.id != result.ID || call.ctx.Err() != nil {
		return
	}
	select {
	case call.reply <- result:
	default:
	}
}

func (s *Server) previewClipboard(w http.ResponseWriter, r *http.Request) error {
	w.Header().Set("Cache-Control", "no-store")
	var body struct {
		Kind string `json:"kind"`
		Text string `json:"text"`
	}
	if err := readJSON(w, r, video.ClipboardEnvelope, &body); err != nil {
		return err
	}
	event := video.Input{Kind: body.Kind, Text: body.Text, ClipboardID: id()}
	if !event.ClipboardRequest() {
		return fail(422, "剪贴板仅支持 1 至 16384 字节的纯文本")
	}
	key := r.PathValue("preview")
	ctx, cancel := context.WithTimeout(r.Context(), 4*time.Second)
	defer cancel()
	r = r.WithContext(ctx)
	s.mu.Lock()
	defer s.mu.Unlock()
	actor, err := s.identify(r, true, false)
	if err != nil {
		return err
	}
	if !actor.canControl() {
		return fail(403, "未开通剪贴板权限")
	}
	now := time.Now()
	view, _, err := s.ownerPreview(ctx, actor, key, now)
	if err != nil {
		return err
	}
	task := s.run.captures[view.instance]
	if task == nil || task.video == nil || !task.video.clipboard || !task.video.publishing || task.video.inputs == nil || task.video.subscribers[key] == nil || !task.issuedUntil.After(now) {
		return fail(409, "请连接支持剪贴板的实时预览")
	}
	relay := task.video
	if relay.pending != nil {
		return fail(429, "此实例正在传输剪贴板，请稍后重试")
	}
	call := &clipboardCall{id: event.ClipboardID, preview: key, sub: relay.subscribers[key], ctx: ctx, reply: make(chan video.ClipboardReply, 1)}
	relay.pending = call
	defer func() { relay.pending = nil }()
	select {
	case relay.inputs <- previewInput{epoch: view.inputEpoch, preview: key, event: event, expires: minTime(view.expires, now.Add(2*time.Second))}:
	default:
		return fail(429, "控制请求过多")
	}
	s.mu.Unlock()
	var result video.ClipboardReply
	select {
	case result = <-call.reply:
	case <-ctx.Done():
	}
	s.mu.Lock()
	if ctx.Err() != nil {
		return fail(504, "剪贴板传输超时，请核实设备状态")
	}
	actor, err = s.identify(r, true, false)
	if err != nil {
		return err
	}
	if call.revoked || !actor.canControl() {
		return fail(403, "剪贴板权限已关闭")
	}
	if _, _, err = s.ownerPreview(ctx, actor, key, time.Now()); err != nil {
		return err
	}
	if s.run.captures[view.instance] != task || !relay.publishing || relay.subscribers[key] != call.sub || !task.issuedUntil.After(time.Now()) {
		return fail(409, "预览已经变更")
	}
	switch result.Error {
	case "":
	case "large":
		return fail(422, "云手机剪贴板超过 16 KiB")
	case "empty", "unsynced":
		return fail(409, "未收到可用文字，请先在云手机复制文字并重新连接预览")
	case "busy":
		return fail(429, "设备正忙，请稍后重试")
	default:
		return fail(502, "未能确认剪贴板操作，请检查设备或重新连接预览")
	}
	if event.Kind == "clipboard_get" {
		if !video.ClipboardText(result.Text) {
			return fail(422, "未收到有效的剪贴板文字")
		}
		writeJSON(w, 200, map[string]string{"text": result.Text})
	} else {
		w.WriteHeader(204)
	}
	return nil
}

// The caller holds s.mu. A quick re-grant must not revive an earlier read.
func (s *Server) revokeClipboard(key, instance string) {
	task := s.run.captures[instance]
	if task == nil || task.video == nil {
		return
	}
	call := task.video.pending
	if call == nil || call.preview != key {
		return
	}
	call.revoked = true
	select {
	case call.reply <- video.ClipboardReply{Error: "revoked"}:
	default:
	}
}
