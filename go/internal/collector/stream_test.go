package collector

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/coder/websocket"
	"mumu-cloud/internal/video"
)

type closingSource struct{}

func (closingSource) StreamVideo(ctx context.Context, _ Device, _ func([]byte) error) error {
	<-ctx.Done()
	return net.ErrClosed
}
func (m closingSource) StreamInteractive(ctx context.Context, d Device, send func([]byte) error, _ <-chan video.Input, _ func(video.ClipboardReply)) error {
	return m.StreamVideo(ctx, d, send)
}

func TestStreamCloseReason(t *testing.T) {
	for _, code := range []websocket.StatusCode{websocket.StatusNormalClosure, websocket.StatusInternalError} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			conn, err := websocket.Accept(w, r, nil)
			if err != nil {
				t.Error(err)
				return
			}
			_ = conn.Close(code, "end")
		}))
		for _, interactive := range []bool{true, false} {
			r := Runner{video: closingSource{}, transport: transport{url: srv.URL, client: srv.Client()}}
			if interactive {
				r.interactive = closingSource{}
			}
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			err := r.stream(ctx, Device{ID: "test"}, "task")
			cancel()
			if code == websocket.StatusNormalClosure && !errors.Is(err, errTaskEnded) || code != websocket.StatusNormalClosure && websocket.CloseStatus(err) != code {
				t.Fatal(code, interactive, err)
			}
		}
		srv.Close()
	}
}
