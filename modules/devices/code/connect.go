package deviceagent

import (
	"context"
	"net/http"
	"strconv"
	"time"

	"clara/pkg/appwire"
	"github.com/coder/websocket"
)

// connect returns true only when Cloud rejected or revoked the session.
func connect(ctx context.Context, config Session, update func(State)) bool {
	address := config.Instance + "/api/desktop/connect?version=" + strconv.Itoa(appwire.DesktopVersion)
	backoff := time.Second
	update(Connecting)
	for ctx.Err() == nil {
		initCtx, cancel := context.WithTimeout(ctx, RequestTimeout(ctx))
		//nolint:bodyclose // websocket.Dial owns the handshake body, including on failure.
		connection, response, err := websocket.Dial(initCtx, address, &websocket.DialOptions{
			HTTPClient: cloudHTTP,
			HTTPHeader: http.Header{"Authorization": {"Bearer " + config.Token}},
		})
		cancel()
		if response != nil && response.StatusCode == http.StatusUnauthorized && response.Header.Get("Clara-Error-Code") == "login_required" {
			return true
		}
		if err == nil {
			backoff = time.Second
			err = serveConnection(ctx, connection, func(enabled bool) {
				if enabled {
					update(Connected)
				} else {
					update(Paused)
				}
			})
			_ = connection.CloseNow()
			if websocket.CloseStatus(err) == websocket.StatusPolicyViolation {
				return true
			}
		}
		if ctx.Err() != nil {
			return false
		}
		update(Reconnecting)
		select {
		case <-ctx.Done():
			return false
		case <-time.After(backoff):
			backoff = min(backoff*2, 30*time.Second)
		}
	}
	return false
}
