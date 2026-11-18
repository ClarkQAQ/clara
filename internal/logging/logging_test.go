package logging

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"clara-cloud/internal/config"
)

func TestLoggingLocalAndGluglog(t *testing.T) {
	var mu sync.Mutex
	var uploaded []map[string]string
	collector := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/logs/api/insert" || r.Header.Get("Content-Encoding") != "gzip" {
			t.Errorf("collector request: %s %s (%s)", r.Method, r.URL.Path, r.Header.Get("Content-Encoding"))
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		fields := r.URL.Query()["stream_fields"]
		if r.URL.Query().Get("tenant_id") != "clara-test" || !reflect.DeepEqual(fields, []string{"_host", "_environment"}) {
			t.Errorf("collector query: %s", r.URL.RawQuery)
		}
		body, err := gzip.NewReader(r.Body)
		if err != nil {
			t.Errorf("collector gzip: %v", err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		defer body.Close()
		decoder := json.NewDecoder(body)
		var batch []map[string]string
		for {
			var record map[string]string
			err := decoder.Decode(&record)
			if err == io.EOF {
				break
			}
			if err != nil {
				t.Errorf("collector JSON: %v", err)
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			batch = append(batch, record)
		}
		mu.Lock()
		uploaded = append(uploaded, batch...)
		mu.Unlock()
		w.WriteHeader(http.StatusNoContent)
	}))
	defer collector.Close()

	file := filepath.Join(t.TempDir(), "clara.jsonl")
	logger, closeLogs, err := New(config.Env{
		Debug: true, StdLogLevel: "error", LogFile: file,
		GluglogEndpoint: collector.URL + "/logs", GluglogTenantID: "clara-test", GluglogLevel: slog.LevelInfo,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer closeLogs()
	ctx, cancel := context.WithCancel(WithRunID(WithRequestID(t.Context(), "request-1"), "run-1"))
	cancel()
	logger.DebugContext(ctx, "local debug", "bytes", 20)
	logger.With("token", "hidden-token").WithGroup("http").With("status", 200).InfoContext(ctx, "completed",
		slog.Group("upstream", "Authorization", "hidden-auth", "response_body", "hidden-body"),
	)
	logger.With("request_id", "request-2").WithGroup("Headers").InfoContext(ctx, "explicit id", "X-Custom", "hidden-header")
	closeLogs()
	closeLogs()

	local, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(local), "hidden-") {
		t.Fatalf("sensitive value written to local log: %s", local)
	}
	decoder := json.NewDecoder(bytes.NewReader(local))
	var localRecords []map[string]any
	for {
		var record map[string]any
		err := decoder.Decode(&record)
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		localRecords = append(localRecords, record)
	}
	if len(localRecords) != 3 || localRecords[0]["level"] != "DEBUG" || localRecords[0]["source"] == nil {
		t.Fatalf("local records: %s", local)
	}
	if localRecords[1]["request_id"] != "request-1" || localRecords[1]["run_id"] != "run-1" || localRecords[2]["request_id"] != "request-2" {
		t.Fatalf("local correlation: %s", local)
	}

	mu.Lock()
	defer mu.Unlock()
	if len(uploaded) != 2 {
		t.Fatalf("uploaded records: %#v", uploaded)
	}
	record := uploaded[0]
	if record["_msg"] != "completed" || record["level"] != "INFO" || record["_host"] == "" || record["_environment"] != "development" || record["source"] == "" {
		t.Fatalf("uploaded metadata: %#v", record)
	}
	if record["request_id"] != "request-1" || record["run_id"] != "run-1" || uploaded[1]["request_id"] != "request-2" || record["http.status"] != "200" {
		t.Fatalf("uploaded correlation: %#v", uploaded)
	}
	if record["token"] != "[redacted]" || record["http.upstream.Authorization"] != "[redacted]" || record["http.upstream.response_body"] != "[redacted]" || uploaded[1]["Headers"] != "[redacted]" {
		t.Fatalf("uploaded redaction: %#v", uploaded)
	}
}

func TestRemoteQueueFullDoesNotBlockLocalLogging(t *testing.T) {
	var local bytes.Buffer
	output := &remoteOutput{queue: make(chan remoteRecord, 1)}
	remote := remoteHandler{Handler: slog.NewTextHandler(io.Discard, nil), sink: output}
	logger := slog.New(slog.NewMultiHandler(slog.NewTextHandler(&local, nil), remote))
	done := make(chan struct{})
	go func() {
		defer close(done)
		logger.Info("first record")
		logger.Info("second record")
	}()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("logging blocked on remote queue")
	}
	if !strings.Contains(local.String(), "first record") || !strings.Contains(local.String(), "second record") {
		t.Fatalf("missing local records: %s", local.String())
	}
	if len(output.queue) != 1 || output.dropped.Load() != 1 {
		t.Fatalf("queued %d, dropped %d", len(output.queue), output.dropped.Load())
	}
}

func TestLogFileWriteFailureIsReportedLocally(t *testing.T) {
	file, err := os.CreateTemp(t.TempDir(), "logs")
	if err != nil {
		t.Fatal(err)
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
	var console bytes.Buffer
	writer := &fileWriter{file: file, console: slog.New(slog.NewTextHandler(&console, nil))}
	for range 2 {
		if _, err := writer.Write([]byte("record")); err == nil {
			t.Fatal("expected write failure")
		}
	}
	if strings.Count(console.String(), "writing log file failed") != 1 {
		t.Fatalf("missing or repeated file error: %s", console.String())
	}
}

func TestInvalidGluglogEndpointOmitsCredentials(t *testing.T) {
	_, _, err := New(config.Env{GluglogEndpoint: "https://user:hidden-password@example.invalid:invalid-port"})
	if err == nil || strings.Contains(err.Error(), "hidden-password") {
		t.Fatalf("unexpected endpoint error: %v", err)
	}
}
