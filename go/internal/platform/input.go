package platform

import (
	"context"
	"encoding/json"
	"net/http"
	"time"

	"github.com/coder/websocket"
	"mumu-cloud/internal/video"
)

type previewInput struct {
	epoch   uint64
	preview string
	event   video.Input
	expires time.Time
}

func (s *Server) previewInput(w http.ResponseWriter, r *http.Request) error {
	var event video.Input
	if err := readJSON(w, r, 4096, &event); err != nil {
		return err
	}
	if event.ClipboardID != "" || !event.Valid() {
		return fail(422, "控制操作或坐标无效")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	user, err := s.identify(r, true, false)
	if err != nil {
		return err
	}
	if !user.canControl() {
		return fail(403, "当前账号仅可观看")
	}
	now, key := time.Now(), r.PathValue("preview")
	view, _, err := s.ownerPreview(r.Context(), user, key, now)
	if err != nil {
		return err
	}
	task := s.run.captures[view.instance]
	if task == nil || task.video == nil || !task.video.publishing || task.video.inputs == nil ||
		task.video.subscribers[key] == nil || !task.issuedUntil.After(now) {
		return fail(409, "请先连接支持触控的实时预览")
	}
	if event.Shortcut() && !task.video.shortcuts {
		return fail(409, "当前 Agent 不支持快捷操作，请先升级")
	}
	select {
	case task.video.inputs <- previewInput{epoch: view.inputEpoch, preview: key, event: event, expires: minTime(view.expires, now.Add(2*time.Second))}:
		w.WriteHeader(204)
		return nil
	default:
		return fail(429, "控制请求过多")
	}
}

func (s *Server) sendPreviewInputs(ctx context.Context, conn *websocket.Conn, task *capture) {
	for {
		select {
		case <-ctx.Done():
			return
		case input := <-task.video.inputs:
			s.mu.Lock()
			view := s.run.previews[input.preview]
			deadline := minTime(input.expires, minTime(view.expires, task.issuedUntil))
			valid := s.run.captures[view.instance] == task && task.video.subscribers[input.preview] != nil &&
				deadline.After(time.Now())
			if input.event.ClipboardID != "" {
				call := task.video.pending
				valid = valid && call != nil && !call.revoked && call.ctx.Err() == nil && call.id == input.event.ClipboardID && call.preview == input.preview && call.sub == task.video.subscribers[input.preview]
			} else {
				valid = valid && input.epoch == view.inputEpoch
			}
			s.mu.Unlock()
			if !valid {
				continue
			}
			data, _ := json.Marshal(input.event)
			write, cancel := context.WithDeadline(ctx, deadline)
			err := conn.Write(write, websocket.MessageText, data)
			cancel()
			if err != nil {
				return
			}
		}
	}
}
