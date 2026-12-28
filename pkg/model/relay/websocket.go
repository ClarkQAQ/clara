package relay

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"slices"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
)

type socket struct {
	conn   *websocket.Conn
	chains *chainStore
}

func (h *Handler) serveWebSocket(w http.ResponseWriter, r *http.Request) {
	conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{OriginPatterns: []string{"*"}})
	if err != nil {
		return
	}
	conn.SetReadLimit(MaxRequestBodyBytes)
	defer conn.CloseNow()
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	ws := &socket{conn, newChainStore(64)}
	expiry := time.AfterFunc(time.Hour, func() {
		_ = ws.sendError(ctx, http.StatusBadRequest, "websocket_connection_limit_reached", "Open a new WebSocket connection")
		cancel()
	})
	defer expiry.Stop()

	// Keep reading control frames so disconnects cancel an in-flight request.
	frames := make(chan []byte)
	go func() {
		defer cancel()
		for {
			_, raw, err := conn.Read(ctx)
			if err != nil {
				return
			}
			select {
			case frames <- raw:
			case <-ctx.Done():
				return
			}
		}
	}()
	for {
		select {
		case <-ctx.Done():
			return
		case raw := <-frames:
			req := r.Clone(ctx)
			req.Body = io.NopCloser(bytes.NewReader(raw))
			h.handleResponses(nil, req, ws)
		}
	}
}

func (ws *socket) sendError(ctx context.Context, status int, code, message string) error {
	return wsjson.Write(ctx, ws.conn, map[string]any{
		"type": "error", "status": status, "error": map[string]string{"code": code, "message": message},
	})
}

func (s *chainStore) delete(key chainKey) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if entry, ok := s.entries[key]; ok {
		s.bytes -= entry.bytes
		delete(s.entries, key)
		if i := slices.Index(s.order, key); i >= 0 {
			s.order = slices.Delete(s.order, i, i+1)
		}
	}
}
