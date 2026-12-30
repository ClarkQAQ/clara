package logging

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"clara/internal/config"
	"clara/pkg/util/httputil"
	ggclient "gluglog/client"

	"github.com/lmittmann/tint"
	"github.com/mattn/go-colorable"
	"github.com/mattn/go-isatty"
)

func New(cfg config.Env) (*slog.Logger, func(), error) {
	return NewWithHTTPTimeout(cfg, func() time.Duration { return httputil.DefaultTimeout })
}

func NewWithHTTPTimeout(cfg config.Env, requestTimeout func() time.Duration) (*slog.Logger, func(), error) {
	var endpoint *url.URL
	if address := strings.TrimSpace(cfg.GluglogEndpoint); address != "" {
		parsed, err := url.Parse(address)
		if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Hostname() == "" {
			return nil, nil, errors.New("GLUGLOG_ENDPOINT must be an absolute HTTP or HTTPS URL")
		}
		endpoint = parsed
	}

	level := cfg.ConsoleLogLevel()
	console := tint.NewHandler(colorable.NewColorable(os.Stderr), &tint.Options{
		AddSource:  true,
		Level:      level,
		TimeFormat: time.DateTime,
		NoColor:    !isatty.IsTerminal(os.Stderr.Fd()),
	})
	consoleLogger := slog.New(console)
	localHandlers := []slog.Handler{console}
	var file *os.File
	if cfg.LogFile != "" {
		if err := os.MkdirAll(filepath.Dir(cfg.LogFile), 0700); err != nil {
			return nil, nil, err
		}
		var err error
		file, err = os.OpenFile(cfg.LogFile, os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0600)
		if err != nil {
			return nil, nil, err
		}
		writer := &fileWriter{file: file, console: consoleLogger}
		localHandlers = append(localHandlers, slog.NewJSONHandler(writer, &slog.HandlerOptions{AddSource: true, Level: level}))
	}
	local := slog.New(slog.NewMultiHandler(localHandlers...))
	handlers := []slog.Handler{local.Handler()}
	var closeRemote func()
	if endpoint != nil {
		var remote slog.Handler
		remote, closeRemote = newRemoteSink(cfg, endpoint, local, requestTimeout)
		handlers = append(handlers, remote)
	}

	logger := slog.New(attributeHandler{Handler: slog.NewMultiHandler(handlers...)})
	closeLogs := sync.OnceFunc(func() {
		if closeRemote != nil {
			closeRemote()
		}
		if file != nil {
			if err := errors.Join(file.Sync(), file.Close()); err != nil {
				consoleLogger.Error("closing log file failed", "error_type", fmt.Sprintf("%T", err))
			}
		}
	})
	return logger, closeLogs, nil
}

type fileWriter struct {
	file    *os.File
	console *slog.Logger
	report  sync.Once
}

func (w *fileWriter) Write(p []byte) (int, error) {
	n, err := w.file.Write(p)
	if err != nil {
		w.report.Do(func() {
			w.console.Error("writing log file failed", "error_type", fmt.Sprintf("%T", err))
		})
	}
	return n, err
}

func newRemoteSink(cfg config.Env, endpoint *url.URL, local *slog.Logger, requestTimeout func() time.Duration) (slog.Handler, func()) {
	tenant := cfg.GluglogTenantID
	if tenant == "" {
		tenant = "default"
	}
	host, err := os.Hostname()
	if err != nil || host == "" {
		host = "unknown"
	}
	environment := "production"
	if cfg.Debug {
		environment = "development"
	}
	newCollector := func(timeout time.Duration) *ggclient.Handler {
		return ggclient.New(
			ggclient.WithEndpoint(endpoint),
			ggclient.WithTenantID(tenant),
			ggclient.WithStreamFields("_host", "_environment"),
			ggclient.WithMsgField("_msg"),
			ggclient.WithFlushInterval(500*time.Millisecond),
			ggclient.WithMaxBatchSize(500),
			ggclient.WithMaxPending(5000),
			ggclient.WithTimeout(timeout),
			ggclient.WithRetryMax(3),
			ggclient.WithGzip(),
			ggclient.WithAddSource(),
			ggclient.WithLevel(cfg.GluglogLevel),
			ggclient.WithOnSendFailed(func(batchSize int, err error) {
				local.Warn("Gluglog batch failed", "records", batchSize, "error_type", fmt.Sprintf("%T", err))
			}),
		)
	}
	labels := []slog.Attr{slog.String("_host", host), slog.String("_environment", environment)}
	sink := &remoteOutput{queue: make(chan slog.Record, 256), done: make(chan struct{})}
	go func() {
		defer close(sink.done)
		ctx := context.Background()
		ticker := time.NewTicker(time.Second)
		defer ticker.Stop()
		reportDropped := func() {
			if count := sink.dropped.Swap(0); count > 0 {
				local.Warn("Gluglog queue full", "dropped_records", count)
			}
		}
		var collector *ggclient.Handler
		var handler slog.Handler
		var timeout time.Duration
		flush := func() {
			if collector != nil {
				if err := collector.Close(); err != nil {
					local.Warn("closing Gluglog failed", "error_type", fmt.Sprintf("%T", err))
				}
			}
		}
		defer reportDropped()
		defer flush()
		for {
			select {
			case item, open := <-sink.queue:
				if !open {
					return
				}
				// Gluglog fixes the HTTP timeout when a collector is created.
				// Drain the preceding batch before using a different value.
				if next := requestTimeout(); collector == nil || timeout != next {
					flush()
					timeout = next
					collector = newCollector(next)
					handler = collector.WithAttrs(labels)
				}
				if err := handler.Handle(ctx, item); err != nil {
					local.Warn("Gluglog record failed", "error_type", fmt.Sprintf("%T", err))
				}
			case <-ticker.C:
				reportDropped()
			}
		}
	}()
	return remoteHandler{level: cfg.GluglogLevel, sink: sink}, func() {
		sink.mu.Lock()
		sink.closed = true
		close(sink.queue)
		sink.mu.Unlock()
		<-sink.done
	}
}

type remoteOutput struct {
	mu      sync.RWMutex
	queue   chan slog.Record
	done    chan struct{}
	closed  bool
	dropped atomic.Uint64
}

type remoteHandler struct {
	level slog.Level
	sink  *remoteOutput
}

func (h remoteHandler) Enabled(_ context.Context, level slog.Level) bool { return level >= h.level }

func (h remoteHandler) Handle(_ context.Context, r slog.Record) error {
	h.sink.mu.RLock()
	defer h.sink.mu.RUnlock()
	if h.sink.closed {
		return nil
	}
	select {
	case h.sink.queue <- r.Clone():
	default:
		h.sink.dropped.Add(1)
	}
	return nil
}

func (h remoteHandler) WithAttrs(attrs []slog.Attr) slog.Handler {
	return attributeHandler{Handler: h}.WithAttrs(attrs)
}

func (h remoteHandler) WithGroup(name string) slog.Handler {
	return attributeHandler{Handler: h}.WithGroup(name)
}
