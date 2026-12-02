package telegram

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"syscall"
	"time"

	"github.com/gotd/td/exchange"
	"github.com/gotd/td/tgerr"
)

func (a *Adapter) logFileFailure(ctx context.Context, stage string, size int, started time.Time, err error) {
	if a.log == nil {
		return
	}
	attrs := append(telegramErrorAttrs(err), slog.String("stage", stage), slog.Int("file_bytes", size),
		slog.Duration("duration", time.Since(started)))
	a.log.LogAttrs(ctx, slog.LevelWarn, "Telegram file delivery failed", attrs...)
}

func telegramErrorAttrs(err error) []slog.Attr {
	if rpc, ok := tgerr.As(err); ok {
		attrs := []slog.Attr{slog.String("reason", "rpc_error"), slog.Int("rpc_code", rpc.Code)}
		// RPC messages can contain server-provided text. Log only recognized names.
		switch rpc.Type {
		case "ACCESS_TOKEN_EXPIRED", "ACCESS_TOKEN_INVALID", "API_ID_INVALID", "API_ID_PUBLISHED_FLOOD",
			"AUTH_KEY_DUPLICATED", "AUTH_KEY_INVALID", "AUTH_KEY_UNREGISTERED", "BOT_INVALID",
			"FILE_PARTS_INVALID", "FILE_PART_EMPTY", "FILE_PART_INVALID", "FILE_PART_SIZE_CHANGED", "FILE_PART_SIZE_INVALID",
			"FILE_PART_TOO_BIG", "FILE_PART_TOO_SMALL", "FLOOD_PREMIUM_WAIT",
			"FLOOD_WAIT", "INTERNAL", "NETWORK_MIGRATE", "PHONE_MIGRATE", "SESSION_EXPIRED", "SESSION_REVOKED", "USER_MIGRATE":
			attrs = append(attrs, slog.String("rpc_error", rpc.Type))
		}
		return attrs
	}

	reason := "connection_error"
	var network net.Error
	switch {
	case err == nil:
		reason = "connection_ended"
	case errors.Is(err, errIdentity):
		reason = "bot_identity_mismatch"
	case errors.Is(err, errSessionLost):
		reason = "session_authorization_lost"
	case errors.Is(err, exchange.ErrKeyFingerprintNotFound):
		reason = "server_key_unrecognized"
	case errors.Is(err, io.EOF), errors.Is(err, io.ErrUnexpectedEOF), errors.Is(err, net.ErrClosed), errors.Is(err, syscall.EPIPE):
		reason = "connection_closed"
	case errors.Is(err, syscall.ECONNRESET):
		reason = "connection_reset"
	case errors.Is(err, syscall.ECONNREFUSED):
		reason = "connection_refused"
	case errors.Is(err, syscall.ENETUNREACH), errors.Is(err, syscall.EHOSTUNREACH):
		reason = "network_unreachable"
	case errors.Is(err, context.DeadlineExceeded), errors.As(err, &network) && network.Timeout():
		reason = "network_timeout"
	case errors.Is(err, context.Canceled):
		reason = "canceled"
	case errors.As(err, &network):
		reason = "network_error"
	}
	return []slog.Attr{slog.String("reason", reason), slog.String("error_type", fmt.Sprintf("%T", err))}
}
