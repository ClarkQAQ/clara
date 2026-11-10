package logging

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"github.com/mattn/go-isatty"
)

type record struct {
	handler slog.Handler
	entry   slog.Record
}

type output struct {
	mu     sync.RWMutex
	queue  chan record
	done   chan struct{}
	closed bool
}

type async struct {
	slog.Handler
	output *output
}

func (h async) Handle(ctx context.Context, r slog.Record) error {
	h.output.mu.RLock()
	defer h.output.mu.RUnlock()
	if h.output.closed {
		return nil
	}
	select {
	case h.output.queue <- record{h.Handler, r.Clone()}:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (h async) WithAttrs(attrs []slog.Attr) slog.Handler {
	return async{h.Handler.WithAttrs(attrs), h.output}
}

func (h async) WithGroup(name string) slog.Handler {
	return async{h.Handler.WithGroup(name), h.output}
}

type colorWriter struct {
	writer io.Writer
}

func (c colorWriter) Write(p []byte) (int, error) {
	color := "\x1b[38;5;218m"
	switch line := string(p); {
	case strings.Contains(line, " level=ERROR "):
		color = "\x1b[1;38;5;204m"
	case strings.Contains(line, " level=WARN "):
		color = "\x1b[38;5;223m"
	case strings.Contains(line, " level=DEBUG "):
		color = "\x1b[38;5;183m"
	}
	_, err := fmt.Fprintf(c.writer, "%s%s\x1b[0m\n", color, strings.TrimSuffix(string(p), "\n"))
	if err != nil {
		return 0, err
	}
	return len(p), nil
}

func New(level, file string) (*slog.Logger, func(), error) {
	var minimum slog.Level
	if minimum.UnmarshalText([]byte(level)) != nil {
		minimum = slog.LevelInfo
	}
	options := &slog.HandlerOptions{Level: minimum, ReplaceAttr: func(_ []string, attr slog.Attr) slog.Attr {
		switch strings.ToLower(attr.Key) {
		case "password", "token", "authorization", "api_key", "private_key", "body":
			return slog.String(attr.Key, "[redacted]")
		default:
			return attr
		}
	}}
	var handler slog.Handler = slog.NewJSONHandler(os.Stdout, options)
	if isatty.IsTerminal(os.Stdout.Fd()) {
		handler = slog.NewTextHandler(colorWriter{os.Stdout}, options)
	}
	var collector *os.File
	if file != "" {
		if err := os.MkdirAll(filepath.Dir(file), 0700); err != nil {
			return nil, nil, err
		}
		var err error
		collector, err = os.OpenFile(file, os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0600)
		if err != nil {
			return nil, nil, err
		}
		handler = fanout{handler, slog.NewJSONHandler(collector, options)}
	}
	out := &output{queue: make(chan record, 256), done: make(chan struct{})}
	go func() {
		defer close(out.done)
		for item := range out.queue {
			if err := item.handler.Handle(context.Background(), item.entry); err != nil {
				_, _ = fmt.Fprintf(os.Stderr, "Clara log sink failed (%T)\n", err)
			}
		}
		if collector != nil {
			_ = collector.Sync()
			_ = collector.Close()
		}
	}()
	return slog.New(async{handler, out}), func() {
		out.mu.Lock()
		if !out.closed {
			out.closed = true
			close(out.queue)
		}
		out.mu.Unlock()
		<-out.done
	}, nil
}

type fanout []slog.Handler

func (handlers fanout) Enabled(ctx context.Context, level slog.Level) bool {
	for _, handler := range handlers {
		if handler.Enabled(ctx, level) {
			return true
		}
	}
	return false
}

func (handlers fanout) Handle(ctx context.Context, r slog.Record) error {
	var failure error
	for _, handler := range handlers {
		if handler.Enabled(ctx, r.Level) {
			failure = errors.Join(failure, handler.Handle(ctx, r.Clone()))
		}
	}
	return failure
}

func (handlers fanout) WithAttrs(attrs []slog.Attr) slog.Handler {
	values := make(fanout, 0, len(handlers))
	for _, handler := range handlers {
		values = append(values, handler.WithAttrs(slices.Clone(attrs)))
	}
	return values
}

func (handlers fanout) WithGroup(name string) slog.Handler {
	values := make(fanout, 0, len(handlers))
	for _, handler := range handlers {
		values = append(values, handler.WithGroup(name))
	}
	return values
}
