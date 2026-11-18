package logging

import (
	"context"
	"log/slog"
	"slices"
	"strings"
)

type contextKey int

const (
	requestIDKey contextKey = iota
	runIDKey
)

func WithRequestID(ctx context.Context, id string) context.Context {
	return context.WithValue(ctx, requestIDKey, id)
}

func RequestID(ctx context.Context) string {
	id, _ := ctx.Value(requestIDKey).(string)
	return id
}

func WithRunID(ctx context.Context, id string) context.Context {
	return context.WithValue(ctx, runIDKey, id)
}

func RunID(ctx context.Context) string {
	id, _ := ctx.Value(runIDKey).(string)
	return id
}

type attributeHandler struct {
	slog.Handler
	scopes []attributeScope
}

type attributeScope struct {
	name  string
	attrs []slog.Attr
}

func (h attributeHandler) Handle(ctx context.Context, r slog.Record) error {
	attrs := make([]slog.Attr, 0, r.NumAttrs())
	r.Attrs(func(attr slog.Attr) bool {
		attrs = append(attrs, redactAttribute(attr))
		return true
	})
	for i := len(h.scopes) - 1; i >= 0; i-- {
		scope := h.scopes[i]
		attrs = slices.Concat(scope.attrs, attrs)
		if scope.name != "" && len(attrs) > 0 {
			if sensitiveAttribute(scope.name) {
				attrs = []slog.Attr{slog.String(scope.name, "[redacted]")}
			} else {
				attrs = []slog.Attr{slog.GroupAttrs(scope.name, attrs...)}
			}
		}
	}
	if id := RequestID(ctx); id != "" && !hasAttribute(attrs, "request_id") {
		attrs = append(attrs, slog.String("request_id", id))
	}
	if id := RunID(ctx); id != "" && !hasAttribute(attrs, "run_id") {
		attrs = append(attrs, slog.String("run_id", id))
	}
	record := slog.NewRecord(r.Time, r.Level, r.Message, r.PC)
	record.AddAttrs(attrs...)
	return h.Handler.Handle(ctx, record)
}

func (h attributeHandler) WithAttrs(attrs []slog.Attr) slog.Handler {
	scopes := slices.Clone(h.scopes)
	if len(scopes) == 0 {
		scopes = append(scopes, attributeScope{})
	}
	scope := &scopes[len(scopes)-1]
	scope.attrs = slices.Concat(scope.attrs, redactAttributes(attrs))
	h.scopes = scopes
	return h
}

func (h attributeHandler) WithGroup(name string) slog.Handler {
	if name != "" {
		h.scopes = append(slices.Clone(h.scopes), attributeScope{name: name})
	}
	return h
}

func hasAttribute(attrs []slog.Attr, name string) bool {
	for _, attr := range attrs {
		if attr.Key == name {
			return true
		}
		if attr.Key == "" && attr.Value.Kind() == slog.KindGroup && hasAttribute(attr.Value.Group(), name) {
			return true
		}
	}
	return false
}

func redactAttributes(attrs []slog.Attr) []slog.Attr {
	redacted := make([]slog.Attr, len(attrs))
	for i, attr := range attrs {
		redacted[i] = redactAttribute(attr)
	}
	return redacted
}

func redactAttribute(attr slog.Attr) slog.Attr {
	if sensitiveAttribute(attr.Key) {
		return slog.String(attr.Key, "[redacted]")
	}
	attr.Value = attr.Value.Resolve()
	if attr.Value.Kind() == slog.KindGroup {
		attr.Value = slog.GroupValue(redactAttributes(attr.Value.Group())...)
	}
	return attr
}

func sensitiveAttribute(key string) bool {
	switch strings.ReplaceAll(strings.ToLower(key), "-", "_") {
	case "password", "app_password", "token", "access_token", "refresh_token", "id_token", "bearer_token",
		"authorization", "proxy_authorization", "cookie", "set_cookie", "api_key", "x_api_key",
		"private_key", "ssh_private_key", "secret", "secret_key", "client_secret", "session_secret",
		"headers", "request_headers", "response_headers", "body", "request_body", "response_body",
		"prompt", "messages", "tool_input", "tool_output":
		return true
	default:
		return false
	}
}
