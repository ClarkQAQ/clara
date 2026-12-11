package deviceagent

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"strings"
	"time"

	"clara/pkg/appwire"
	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
)

func deviceName() string {
	name, _ := os.Hostname()
	name = strings.TrimSuffix(name, ".local")
	if name == "" {
		return "Clara Code"
	}
	return name
}

func (p *profile) connect() {
	address := *p.cloud
	address.Scheme = "wss"
	if p.cloud.Scheme == "http" {
		address.Scheme = "ws"
	}
	address.Path = "/api/desktop/connect"
	query := address.Query()
	query.Set("device_id", p.device)
	query.Set("device_name", deviceName())
	address.RawQuery = query.Encode()
	backoff := time.Second
	for p.ctx.Err() == nil {
		initCtx, cancel := context.WithTimeout(p.ctx, 10*time.Second)
		//nolint:bodyclose // websocket.Dial owns the handshake body, including on failure.
		connection, response, err := websocket.Dial(initCtx, address.String(), &websocket.DialOptions{
			HTTPClient: cloudHTTP,
			HTTPHeader: http.Header{"Authorization": {"Bearer " + p.token}},
		})
		cancel()
		if p.ctx.Err() != nil {
			if connection != nil {
				_ = connection.CloseNow()
			}
			return
		}
		if response != nil && response.StatusCode == http.StatusUnauthorized {
			p.cancel(ErrSignedOut)
			return
		}
		if err == nil {
			backoff = time.Second
			p.serveConnection(connection)
		}
		timer := time.NewTimer(backoff)
		select {
		case <-p.ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
		backoff = min(backoff*2, 30*time.Second)
	}
}

func (p *profile) serveConnection(connection *websocket.Conn) {
	connection.SetReadLimit(appwire.DesktopRequestMaxBytes + 1024)
	ctx, cancel := context.WithCancel(p.ctx)
	defer cancel()
	defer connection.CloseNow()
	for {
		var request appwire.DesktopEnvelope
		if err := wsjson.Read(ctx, connection, &request); err != nil {
			if websocket.CloseStatus(err) == websocket.StatusPolicyViolation {
				p.cancel(ErrSignedOut)
			}
			return
		}
		p.calls.Go(func() {
			reply := appwire.DesktopEnvelope{Version: appwire.DesktopVersion, ID: request.ID}
			var err error
			if request.Version != appwire.DesktopVersion || request.Method == "" || request.ID == "" {
				err = errInvalid
			} else {
				var result any
				result, err = p.call(ctx, request.ID, request.Method, request.Params)
				if err == nil {
					reply.Result, err = json.Marshal(result)
					if err == nil && len(reply.Result) > appwire.DesktopResultMaxBytes-1024 {
						reply.Result = nil
						err = fail("desktop_result_too_large", "The device response is too large")
					}
				}
			}
			if err != nil {
				reply.Error = &appwire.DesktopError{Code: "desktop_error", Message: "The device could not complete the request"}
				var request *requestError
				if errors.As(err, &request) {
					reply.Error.Code, reply.Error.Message = request.Code, request.Message
				} else {
					slog.Warn("Device request failed", "error", err)
				}
			}
			_ = wsjson.Write(ctx, connection, reply)
		})
	}
}
