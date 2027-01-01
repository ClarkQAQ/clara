package transport

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"sync"
	"syscall"
	"time"

	"clara/internal/apperror"
	"clara/internal/logging"
	"clara/pkg/util/transferidle"
)

type idleBody struct {
	io.ReadCloser
	control *http.ResponseController
	timeout time.Duration
	policy  func(time.Duration) time.Duration
	upload  *uploadRead
}

type uploadRead struct {
	mu                 sync.Mutex
	closed             bool
	ctx                context.Context
	log                *slog.Logger
	declared, received int64
	failure            string
	readErr            error
}

func LimitBody(w http.ResponseWriter, r *http.Request, timeout time.Duration, policy func(*http.Request, time.Duration) time.Duration) {
	b := &idleBody{ReadCloser: r.Body, control: http.NewResponseController(w), timeout: timeout}
	if policy != nil {
		b.policy = func(t time.Duration) time.Duration { return policy(r, t) }
	}
	r.Body = b
}

// Evaluate the module policy once, after the handler selects a default.
func (b *idleBody) applyPolicy() {
	if b.policy != nil {
		b.timeout = b.policy(b.timeout)
		b.policy = nil
	}
}

// UploadRequest lets the handler that consumes the file select its idle limit.
func UploadRequest(w http.ResponseWriter, r *http.Request, timeout time.Duration, log *slog.Logger) *http.Request {
	b, ok := r.Body.(*idleBody)
	if !ok {
		b = &idleBody{ReadCloser: r.Body, control: http.NewResponseController(w)}
	}
	b.timeout = timeout
	b.applyPolicy()
	b.upload = &uploadRead{ctx: r.Context(), log: log, declared: r.ContentLength}
	ctx := r.Context()
	if b.timeout > 0 && !transferidle.Owned(ctx) {
		ctx = transferidle.WithUploadTimeout(ctx, b.timeout)
	}
	req := r.WithContext(ctx)
	req.Body = b
	return req
}

// Closing a cancelled archive part must release a blocked network read.
func (b *idleBody) Close() error {
	if u := b.upload; u != nil {
		u.mu.Lock()
		u.closed = true
		_ = b.control.SetReadDeadline(time.Now())
		u.mu.Unlock()
	}
	return b.ReadCloser.Close()
}

func (b *idleBody) Read(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	b.applyPolicy()
	u := b.upload
	if u != nil {
		u.mu.Lock()
		// A prefix probe may accept a short read or consume an error with
		// the last byte. Never let a later EOF turn that failure into success.
		if err := u.readErr; err != nil {
			u.mu.Unlock()
			return 0, err
		}
		if u.closed {
			u.mu.Unlock()
			return 0, net.ErrClosed
		}
	}
	deadline := time.Now().Add(b.timeout)
	armed := b.timeout > 0 && b.control.SetReadDeadline(deadline) == nil
	if u != nil {
		u.mu.Unlock()
	}
	var n int
	var err error
	for n == 0 && err == nil {
		n, err = b.ReadCloser.Read(p)
		if n == 0 && err == nil && b.timeout > 0 && !time.Now().Before(deadline) {
			err = os.ErrDeadlineExceeded
		}
	}
	if u != nil {
		u.mu.Lock()
		defer u.mu.Unlock()
		u.received += int64(n)
		if err == io.EOF && u.received < u.declared {
			err = io.ErrUnexpectedEOF
		}
		if err != nil && err != io.EOF {
			u.readErr = err
			u.failed(err)
		}
	}
	// Leave a failed read interrupted while net/http drains the request.
	if armed && (u == nil || !u.closed && u.failure == "") {
		_ = b.control.SetReadDeadline(time.Time{})
	}
	return n, err
}

func (u *uploadRead) failed(err error) {
	var network net.Error
	switch {
	case u.closed, errors.Is(err, context.Canceled):
		u.failure = "request_canceled"
	case errors.Is(err, context.DeadlineExceeded):
		u.failure = "request_deadline"
	case errors.As(err, &network) && network.Timeout():
		u.failure = "upload_idle_timeout"
	case errors.Is(err, io.ErrUnexpectedEOF):
		u.failure = "unexpected_eof"
	case errors.Is(err, syscall.ECONNRESET), errors.Is(err, syscall.ECONNABORTED):
		u.failure = "connection_reset"
	case errors.Is(err, net.ErrClosed), errors.Is(err, io.ErrClosedPipe), errors.Is(err, syscall.EPIPE):
		u.failure = "connection_closed"
	case errors.Is(u.ctx.Err(), context.Canceled):
		u.failure = "request_canceled"
	default:
		u.failure = "read_error"
	}
	if u.log != nil {
		u.log.WarnContext(u.ctx, "upload read failed", "request_id", logging.RequestID(u.ctx), "reason", u.failure, "declared_bytes", u.declared, "received_bytes", u.received)
	}
}

func IsUpload(r *http.Request) bool {
	b, ok := r.Body.(*idleBody)
	return ok && b.upload != nil
}

// WriteUploadError checks the original reader even if a multipart parser replaced its error.
func WriteUploadError(w http.ResponseWriter, r *http.Request) bool {
	b, ok := r.Body.(*idleBody)
	if !ok || b.upload == nil {
		return false
	}
	b.upload.mu.Lock()
	failure := b.upload.failure
	b.upload.mu.Unlock()
	switch failure {
	case "upload_idle_timeout":
		apperror.WriteHTTP(w, http.StatusRequestTimeout, "upload_idle_timeout", "The file upload timed out waiting for data")
	case "request_deadline":
		apperror.WriteHTTP(w, http.StatusRequestTimeout, "transfer_timeout", "The file transfer timed out")
	case "unexpected_eof", "connection_reset", "connection_closed", "request_canceled":
		apperror.WriteHTTP(w, http.StatusBadRequest, "transfer_interrupted", "The transfer ended before all bytes were received")
	default:
		return false
	}
	return true
}
