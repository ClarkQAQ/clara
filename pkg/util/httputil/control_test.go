package httputil

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"
	"testing/synctest"
	"time"

	"github.com/coder/websocket"
)

type upgradeWriter struct {
	*httptest.ResponseRecorder
	conn net.Conn
}

func (w upgradeWriter) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	return w.conn, bufio.NewReadWriter(bufio.NewReader(w.conn), bufio.NewWriter(w.conn)), nil
}

func acceptSocket(t *testing.T, conn net.Conn) *websocket.Conn {
	t.Helper()
	r := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "http://example.com/", nil)
	r.Header = http.Header{
		"Connection": {"Upgrade"}, "Upgrade": {"websocket"}, "Sec-Websocket-Version": {"13"},
		"Sec-Websocket-Key": {"dGhlIHNhbXBsZSBub25jZQ=="},
	}
	ws, err := websocket.Accept(upgradeWriter{httptest.NewRecorder(), conn}, r, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ws.CloseNow() })
	return ws
}

func TestWebSocketControlDeadline(t *testing.T) {
	for _, phase := range []string{"read ping", "write pong"} {
		for _, limit := range []time.Duration{10 * time.Second, 3 * time.Second} {
			t.Run(fmt.Sprint(phase, "/", limit), func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					conn, peer := net.Pipe()
					done := make(chan struct{})
					defer func() { _ = peer.Close(); <-done }()
					ws := acceptSocket(t, conn)
					start := time.Now()
					ctx, cancel := context.WithTimeout(t.Context(), limit)
					defer cancel()
					go func() {
						defer close(done)
						defer peer.Close()
						// A masked Ping with one payload byte. The old timer began after this header.
						if _, err := peer.Write([]byte{0x89, 0x81, 1, 2, 3, 4}); err != nil {
							return
						}
						if phase == "read ping" {
							time.Sleep(6 * time.Second)
						}
						if _, err := peer.Write([]byte{'p' ^ 1}); err != nil {
							return
						}
						if phase == "write pong" {
							time.Sleep(6 * time.Second)
						}
						var pong [3]byte
						if _, err := io.ReadFull(peer, pong[:]); err != nil {
							return
						}
						if pong != [3]byte{0x8a, 1, 'p'} {
							t.Errorf("pong = %v", pong)
							return
						}
						_, _ = peer.Write([]byte{0x81, 0x81, 1, 2, 3, 4, 'x' ^ 1})
					}()
					kind, data, err := ws.Read(ctx)
					if limit < 6*time.Second {
						if !errors.Is(err, context.DeadlineExceeded) || time.Since(start) != limit {
							t.Fatalf("deadline after %v: %v", time.Since(start), err)
						}
					} else if err != nil || kind != websocket.MessageText || string(data) != "x" || time.Since(start) != 6*time.Second {
						t.Fatalf("read after %v = %q, %v", time.Since(start), data, err)
					}
				})
			})
		}
	}
}
