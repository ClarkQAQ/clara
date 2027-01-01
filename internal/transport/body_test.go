package transport

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"syscall"
	"testing"
	"testing/iotest"
	"testing/synctest"
	"time"

	"clara/internal/apperror"
	"clara/internal/logging"
	"clara/pkg/util/transferidle"
)

type uploadRecorder struct {
	*httptest.ResponseRecorder
	deadline time.Time
	armed    int
}

func (w *uploadRecorder) SetReadDeadline(at time.Time) error {
	w.deadline = at
	if !at.IsZero() {
		w.armed++
	}
	return nil
}

type readFunc func([]byte) (int, error)

func (f readFunc) Read(buf []byte) (int, error) { return f(buf) }

func TestUploadReadDeadline(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		for _, override := range []bool{false, true} {
			w := &uploadRecorder{ResponseRecorder: httptest.NewRecorder()}
			want := 5 * time.Second
			var policy func(*http.Request, time.Duration) time.Duration
			if override {
				want = 7 * time.Second
				policy = func(_ *http.Request, inherited time.Duration) time.Duration {
					if inherited != 5*time.Second {
						t.Fatal("policy received the HTTP default")
					}
					return want
				}
			}
			r := httptest.NewRequestWithContext(t.Context(), "PUT", "/", strings.NewReader("xyz"))
			reader := r.Body
			empty := true
			r.Body = io.NopCloser(readFunc(func(p []byte) (int, error) {
				if empty {
					if time.Until(w.deadline) != want {
						t.Fatalf("deadline %v, want %v", w.deadline, want)
					}
					time.Sleep(time.Second)
					empty = false
					return 0, nil
				}
				if time.Until(w.deadline) != want-time.Second {
					t.Fatal("empty read renewed deadline")
				}
				time.Sleep(2 * time.Second)
				empty = true
				return reader.Read(p[:1])
			}))
			LimitBody(w, r, time.Second, policy)
			r = UploadRequest(w, r, 5*time.Second, nil)
			if transferidle.UploadTimeout(r.Context(), 0) != want || transferidle.Timeout(r.Context(), time.Second) != time.Second {
				t.Fatal("upload limit not propagated")
			}
			data, err := io.ReadAll(r.Body)
			if err != nil || string(data) != "xyz" || w.armed != 4 || !w.deadline.IsZero() {
				t.Fatalf("data %q deadline %v arms %d: %v", data, w.deadline, w.armed, err)
			}
			time.Sleep(time.Minute)
			if r.Context().Err() != nil || WriteUploadError(w, r) {
				t.Fatal("processing after EOF was interrupted")
			}
		}
	})
}

func TestUploadReadError(t *testing.T) {
	for _, tc := range []struct {
		err    error
		reason string
		status int
		code   string
	}{
		{os.ErrDeadlineExceeded, "upload_idle_timeout", 408, "upload_idle_timeout"},
		{context.DeadlineExceeded, "request_deadline", 408, "transfer_timeout"},
		{io.EOF, "unexpected_eof", 400, "transfer_interrupted"},
		{io.ErrUnexpectedEOF, "unexpected_eof", 400, "transfer_interrupted"},
		{syscall.ECONNRESET, "connection_reset", 400, "transfer_interrupted"},
		{net.ErrClosed, "connection_closed", 400, "transfer_interrupted"},
		{context.Canceled, "request_canceled", 400, "transfer_interrupted"},
		{errors.New("private read error"), "read_error", 0, ""},
	} {
		t.Run(tc.reason, func(t *testing.T) {
			var logs bytes.Buffer
			ctx := logging.WithRequestID(t.Context(), "sample")
			// Deliver the error with the last bytes, then only EOF.
			end := iotest.DataErrReader(io.MultiReader(strings.NewReader("abc"), iotest.ErrReader(tc.err)))
			r := httptest.NewRequestWithContext(ctx, "PUT", "/", io.LimitReader(end, 3))
			r.ContentLength = 5
			w := httptest.NewRecorder()
			r = UploadRequest(w, r, time.Minute, slog.New(slog.NewTextHandler(&logs, nil)))
			first, err := io.ReadAll(r.Body)
			if err == nil || string(first) != "abc" {
				t.Fatalf("first read = %q, %v", first, err)
			}
			if n, next := r.Body.Read(make([]byte, 1)); n != 0 || !errors.Is(next, err) || strings.Count(logs.String(), "upload read failed") != 1 {
				t.Fatalf("lost first read failure: %d, %v after %v (%s)", n, next, err, logs.String())
			}
			if WriteUploadError(w, r) != (tc.status != 0) || tc.status != 0 && w.Code != tc.status || w.Header().Get(apperror.HTTPCodeHeader) != tc.code {
				t.Fatal(w.Code, w.Header())
			}
			for _, want := range []string{"request_id=sample", "reason=" + tc.reason, "declared_bytes=5", "received_bytes=3"} {
				if !strings.Contains(logs.String(), want) || strings.Contains(logs.String(), "private") {
					t.Fatal(logs.String())
				}
			}
		})
	}
}

func TestStalledUpload(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		LimitBody(w, r, time.Minute, nil)
		r = UploadRequest(w, r, 80*time.Millisecond, nil)
		_, _ = io.Copy(io.Discard, r.Body)
		if !WriteUploadError(w, r) {
			t.Error("missing upload diagnosis")
		}
	}))
	defer server.Close()
	dialer := net.Dialer{Timeout: 5 * time.Second}
	conn, err := dialer.DialContext(t.Context(), "tcp", server.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if err = conn.SetDeadline(time.Now().Add(5 * time.Second)); err != nil {
		t.Fatal(err)
	}
	if _, err = fmt.Fprint(conn, "PUT / HTTP/1.1\r\nHost: test\r\nContent-Length: 3\r\n\r\na"); err != nil {
		t.Fatal(err)
	}
	res, err := http.ReadResponse(bufio.NewReader(conn), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	if res.StatusCode != 408 || res.Header.Get(apperror.HTTPCodeHeader) != "upload_idle_timeout" {
		t.Fatal(res.Status, res.Header)
	}
}
