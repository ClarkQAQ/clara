// Package transferidle cancels a transfer when progress stops.
package transferidle

import (
	"context"
	"io"
	"sync"
	"time"
)

// Monitor tracks a single transfer. Its methods may be called concurrently.
type Monitor struct {
	mu      sync.Mutex
	cancel  context.CancelCauseFunc
	timeout time.Duration
	last    time.Time
	timer   *time.Timer
}

// Start preserves the parent's cancellation and deadline. A nonpositive timeout
// disables idle expiry. Stop the monitor when the transfer is complete.
func Start(parent context.Context, timeout time.Duration) (context.Context, *Monitor) {
	ctx, cancel := context.WithCancelCause(parent)
	m := &Monitor{cancel: cancel, timeout: timeout}
	if timeout > 0 {
		m.mu.Lock()
		m.last = time.Now()
		m.timer = time.AfterFunc(timeout, m.expire)
		m.mu.Unlock()
	}
	return ctx, m
}

func (m *Monitor) expire() {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.timer == nil {
		return
	}
	if left := m.timeout - time.Since(m.last); left > 0 {
		m.timer.Reset(left)
		return
	}
	m.timer = nil
	m.cancel(context.DeadlineExceeded)
}

// Progress records new bytes or a completed part. Retries and keepalives are
// not progress. The existing timer checks the latest report on wakeup.
func (m *Monitor) Progress() {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.timer == nil {
		return
	}
	now := time.Now()
	if now.Sub(m.last) >= m.timeout {
		m.timer.Stop()
		m.timer = nil
		m.cancel(context.DeadlineExceeded)
		return
	}
	m.last = now
}

// Finish stops idle expiry after the last byte. The caller can still cancel
// the context while the receiver commits the transfer.
func (m *Monitor) Finish() {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.timer != nil {
		m.timer.Stop()
		m.timer = nil
	}
}

// Stop releases the timer and cancels the transfer context.
func (m *Monitor) Stop() {
	m.Finish()
	m.cancel(nil)
}

type progressReader struct {
	io.Reader
	m *Monitor
}

func (r progressReader) Read(b []byte) (int, error) {
	n, err := r.Reader.Read(b)
	if n > 0 {
		r.m.Progress()
	}
	return n, err
}

// Reader tracks reads without taking ownership of the underlying reader.
func (m *Monitor) Reader(r io.Reader) io.Reader {
	return progressReader{r, m}
}

type progressBody struct {
	progressReader
	closer io.Closer
}

func (r progressBody) Close() error {
	r.m.Stop()
	return r.closer.Close()
}

// ReadCloser tracks reads and stops the monitor on Close.
func (m *Monitor) ReadCloser(r io.ReadCloser) io.ReadCloser {
	return progressBody{progressReader{r, m}, r}
}

type progressWriter struct {
	io.Writer
	m *Monitor
}

func (w progressWriter) Write(b []byte) (int, error) {
	n, err := w.Writer.Write(b)
	if n > 0 {
		w.m.Progress()
	}
	return n, err
}

// Writer tracks writes without taking ownership of the underlying writer.
func (m *Monitor) Writer(w io.Writer) io.Writer {
	return progressWriter{w, m}
}
