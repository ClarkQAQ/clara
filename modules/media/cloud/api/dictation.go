package mediaapi

import (
	"context"
	"errors"
	"io"
	"net/http"

	"clara/internal/apperror"
	"clara/pkg/tool/asr"
	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
)

func (s MediaAPI) Dictate(w http.ResponseWriter, r *http.Request) {
	conn, err := websocket.Accept(w, r, nil)
	if err != nil {
		return
	}
	defer conn.CloseNow()
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	emit := func(update asr.Update) error { return wsjson.Write(ctx, conn, update) }
	var hello struct {
		Token string `json:"token"`
	}
	if err := wsjson.Read(ctx, conn, &hello); err != nil {
		return
	}
	account, err := s.Auth.AuthenticateSession(ctx, "Bearer "+hello.Token)
	if err != nil {
		_ = emit(asr.Update{Type: "error", Reason: "login_required"})
		return
	}
	// PCM is batched by the selected channel, independently of WS frame sizes.
	conn.SetReadLimit(-1)
	reader, writer := io.Pipe()
	defer reader.Close()
	go func() {
		defer cancel()
		defer writer.CloseWithError(context.Canceled)
		for {
			kind, data, err := conn.Read(ctx)
			if err != nil {
				return
			}
			if kind == websocket.MessageText && string(data) == "stop" {
				// Keep reading so closing the socket cancels pending inference.
				_ = writer.Close()
				continue
			}
			if kind != websocket.MessageBinary || len(data)%2 != 0 {
				_ = writer.CloseWithError(asr.ErrInvalid)
				return
			}
			if _, err := writer.Write(data); err != nil {
				return
			}
		}
	}()
	err = s.Agents.Media.Dictate(ctx, account.ID, reader, emit)
	switch {
	case err == nil || ctx.Err() != nil:
	case errors.Is(err, asr.ErrOffline):
		_ = emit(asr.Update{Type: "offline"})
	default:
		detail, ok := apperror.Details(publicASRError(err))
		if !ok {
			detail.Reason = "asr_unavailable"
		}
		_ = emit(asr.Update{Type: "error", Reason: detail.Reason})
	}
}
