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
	preview string
	event   video.Input
	expires time.Time
}

func (s *Server) previewInput(w http.ResponseWriter, r *http.Request) error {
	var event video.Input
	if err := readJSON(w, r, 4096, &event); err != nil {
		return err
	}
	if !event.Valid() {
		return fail(422, "控制操作或坐标无效")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	user, err := s.identify(r, true, false)
	if err != nil {
		return err
	}
	if user.Role != "tenant" && user.Role != "admin" {
		return fail(403, "当前账号只能观看")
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
	select {
	case task.video.inputs <- previewInput{key, event, minTime(view.expires, now.Add(2*time.Second))}:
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
