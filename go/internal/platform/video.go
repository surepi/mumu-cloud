package platform

import (
	"context"
	"log/slog"
	"net/http"
	"time"

	"github.com/coder/websocket"
	"mumu-cloud/internal/video"
)

type videoRelay struct {
	clipboard   bool
	pending     *clipboardCall
	shortcuts   bool
	publishing  bool
	config      []byte
	replay      [][]byte
	replayBytes int
	subscribers map[string]chan []byte
	inputs      chan previewInput
}

func (r *videoRelay) remove(key string) {
	if sub := r.subscribers[key]; sub != nil {
		if call := r.pending; call != nil && call.sub == sub {
			select {
			case call.reply <- video.ClipboardReply{Error: "closed"}:
			default:
			}
		}
		delete(r.subscribers, key)
		close(sub)
	}
}

func (r *videoRelay) publish(packet []byte) {
	switch {
	case packet[0]&video.ConfigFlag != 0:
		r.config, r.replay, r.replayBytes = packet, nil, 0
	case packet[0]&video.KeyFlag != 0:
		r.replay, r.replayBytes = [][]byte{packet}, len(packet)
	case len(r.replay) > 0:
		if len(r.replay) < 48 && r.replayBytes+len(packet) <= 2*video.MaxPayload {
			r.replay = append(r.replay, packet)
			r.replayBytes += len(packet)
		} else {
			r.replay, r.replayBytes = nil, 0
		}
	}
	for key, sub := range r.subscribers {
		select {
		case sub <- packet:
		default:
			r.remove(key)
		}
	}
}

func (s *Server) reserveVideoPublisher(r *http.Request) (*capture, error) {
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	key := r.Header.Get("X-Capture-Task")
	if !runIDPattern.MatchString(key) {
		return nil, fail(422, "视频任务无效")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	capture, err := s.uploadCapture(ctx, r.Header.Get("Authorization"), r.PathValue("instance"), key, time.Now())
	if err != nil {
		return nil, err
	}
	if capture.video == nil || capture.video.publishing {
		return nil, fail(409, "视频任务不可用或已有连接")
	}
	capture.video.publishing = true
	return capture, nil
}

func (s *Server) uploadVideo(w http.ResponseWriter, r *http.Request) error {
	capture, err := s.reserveVideoPublisher(r)
	if err != nil {
		return err
	}
	defer func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		relay := capture.video
		relay.publishing, relay.config, relay.replay, relay.replayBytes = false, nil, nil, 0
		capture.received = time.Time{}
		for key := range relay.subscribers {
			relay.remove(key)
		}
	}()
	conn, err := websocket.Accept(w, r, nil)
	if err != nil {
		return nil
	}
	defer conn.CloseNow()
	conn.SetReadLimit(video.HeaderSize + video.MaxPayload)
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	go func() {
		ticker := time.NewTicker(500 * time.Millisecond)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case now := <-ticker.C:
				s.mu.Lock()
				active := s.run.captures[capture.instance] == capture && capture.issuedUntil.After(now)
				s.mu.Unlock()
				if !active {
					_ = conn.Close(websocket.StatusNormalClosure, "preview ended")
					cancel()
					return
				}
			}
		}
	}()
	if capture.video.inputs != nil {
		go s.sendPreviewInputs(ctx, conn, capture)
	}
	recoveryChecked := false
	for {
		kind, packet, err := conn.Read(ctx)
		if err == nil && kind == websocket.MessageText && capture.video.clipboard {
			s.receiveClipboard(capture, packet)
			continue
		}
		if err != nil || kind != websocket.MessageBinary || !video.Valid(packet) {
			return nil
		}
		s.mu.Lock()
		now := time.Now()
		active := s.run.captures[capture.instance] == capture && capture.issuedUntil.After(now)
		if active {
			capture.video.publish(packet)
			capture.received = now
		}
		s.mu.Unlock()
		if !active {
			_ = conn.Close(websocket.StatusNormalClosure, "preview ended")
			return nil
		}
		// Short previews can finish before the next Agent heartbeat. Record the
		// first keyframe once per connection, without holding the relay lock.
		if !recoveryChecked && packet[0]&video.KeyFlag != 0 && packet[0]&video.ConfigFlag == 0 {
			recoveryChecked = true
			check, done := context.WithTimeout(context.Background(), time.Second)
			_, err := s.db.Exec(check, `UPDATE instances SET recovered_at=$2
 WHERE id=$1 AND fault_kind='capture' AND fault_at <= $2 AND recovered_at IS NULL`, capture.instance, now)
			done()
			if err != nil {
				slog.Warn("记录视频恢复失败", "error", err)
			}
		}
	}
}

func (s *Server) subscribeVideo(r *http.Request, key string) (*capture, [][]byte, chan []byte, error) {
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	s.mu.Lock()
	defer s.mu.Unlock()
	user, err := s.identify(r.WithContext(ctx), false, false)
	if err != nil {
		return nil, nil, nil, err
	}
	view, _, err := s.ownerPreview(ctx, user, key, time.Now())
	if err != nil {
		return nil, nil, nil, err
	}
	capture := s.run.captures[view.instance]
	if capture == nil || capture.video == nil || !capture.issuedUntil.After(time.Now()) {
		return nil, nil, nil, fail(409, "正在等待视频任务")
	}
	relay := capture.video
	initial := make([][]byte, 0, len(relay.replay)+1)
	if len(relay.config) > 0 {
		initial = append(initial, relay.config)
		initial = append(initial, relay.replay...)
	}
	relay.remove(key)
	sub := make(chan []byte, 24)
	relay.subscribers[key] = sub
	return capture, initial, sub, nil
}

func (s *Server) validVideoViewer(key string, capture *capture, sub chan []byte) time.Time {
	s.mu.Lock()
	defer s.mu.Unlock()
	view := s.run.previews[key]
	until := minTime(view.expires, capture.issuedUntil)
	if s.run.captures[view.instance] == capture && capture.video.subscribers[key] == sub && until.After(time.Now()) {
		return until
	}
	return time.Time{}
}

func (s *Server) getVideo(w http.ResponseWriter, r *http.Request) error {
	key := r.PathValue("preview")
	capture, initial, sub, err := s.subscribeVideo(r, key)
	if err != nil {
		return err
	}
	defer func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		if capture.video.subscribers[key] == sub {
			capture.video.remove(key)
		}
	}()
	conn, err := websocket.Accept(w, r, nil)
	if err != nil {
		return nil
	}
	defer conn.CloseNow()
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	ctx = conn.CloseRead(ctx)
	write := func(packet []byte) bool {
		until := s.validVideoViewer(key, capture, sub)
		if until.IsZero() {
			return false
		}
		deadline := minTime(until, time.Now().Add(time.Second))
		send, cancel := context.WithDeadline(ctx, deadline)
		defer cancel()
		return conn.Write(send, websocket.MessageBinary, packet) == nil
	}
	for _, packet := range initial {
		if !write(packet) {
			return nil
		}
	}
	ticker := time.NewTicker(500 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case packet, open := <-sub:
			if !open || !write(packet) {
				return nil
			}
		case <-ticker.C:
			if s.validVideoViewer(key, capture, sub).IsZero() {
				return nil
			}
		}
	}
}
