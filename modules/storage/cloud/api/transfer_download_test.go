package storageapi

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
	"testing/synctest"
	"time"
)

type slowDownloadWriter struct {
	*httptest.ResponseRecorder
	deadline time.Time
	delay    time.Duration
}

func (w *slowDownloadWriter) SetWriteDeadline(d time.Time) error { w.deadline = d; return nil }

func (w *slowDownloadWriter) Write(p []byte) (int, error) {
	time.Sleep(w.delay)
	if !time.Now().Before(w.deadline) {
		return 0, os.ErrDeadlineExceeded
	}
	return w.ResponseRecorder.Write(p)
}

func TestTransferDownloadWriteDeadline(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		sink := &slowDownloadWriter{ResponseRecorder: httptest.NewRecorder(), delay: 2 * time.Second}
		w := TransferWriter{sink, http.NewResponseController(sink), 3 * time.Second}
		data := make([]byte, 96<<10)
		start := time.Now()
		if n, err := w.Write(data); err != nil || n != len(data) || time.Since(start) <= w.timeout || !sink.deadline.IsZero() {
			t.Fatalf("moving download wrote %d bytes after %v with deadline %v: %v", n, time.Since(start), sink.deadline, err)
		}
		sink.delay = 4 * time.Second
		if n, err := w.Write(data); n != 0 || !errors.Is(err, os.ErrDeadlineExceeded) || !sink.deadline.IsZero() {
			t.Fatalf("stalled download wrote %d bytes with deadline %v: %v", n, sink.deadline, err)
		}
	})
}
