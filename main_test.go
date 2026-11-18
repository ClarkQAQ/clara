package main

import (
	"bufio"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"clara-cloud/internal/auth"
	"clara-cloud/internal/config"
	"clara-cloud/internal/db"
	"clara-cloud/internal/testutil"
)

func TestServeValidatesSecretsKeyBeforeCreatingDataDirectory(t *testing.T) {
	for _, test := range []struct {
		name, key, message string
	}{
		{"missing", "", "SECRETS_CONFIG_KEY is required"},
		{"invalid", "bad-key", "SECRETS_CONFIG_KEY must be a base64-encoded 32-byte key"},
	} {
		t.Run(test.name, func(t *testing.T) {
			root := filepath.Join(t.TempDir(), "data")
			err := serve(t.Context(), config.Env{DataRoot: root, SecretsConfigKey: test.key})
			if err == nil || !strings.Contains(err.Error(), test.message) {
				t.Fatalf("serve returned %v, want %q", err, test.message)
			}
			if _, err := os.Stat(root); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("data directory was accessed before validating the key: %v", err)
			}
		})
	}
}

func TestServeFlushesHTTPAndWorkerLogsOnShutdown(t *testing.T) {
	root := t.TempDir()
	webRoot := t.TempDir()
	if err := os.WriteFile(filepath.Join(webRoot, "index.html"), []byte("Clara Cloud"), 0600); err != nil {
		t.Fatal(err)
	}
	cfg := config.Env{
		Listen: "127.0.0.1:0", DataRoot: root, WebRoot: webRoot, ModelDemo: true, BlobBackend: "localfs",
		SecretsConfigKey: base64.StdEncoding.EncodeToString(make([]byte, 32)),
		Debug:            true,
		LogFile:          filepath.Join(root, "clara.jsonl"),
	}
	ctx, cancel := context.WithCancel(t.Context())
	var serveErr error
	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		serveErr = serve(ctx, cfg)
	}()
	t.Cleanup(func() {
		cancel()
		<-stopped
	})
	type logEntry struct {
		Level     string `json:"level"`
		Message   string `json:"msg"`
		Address   string `json:"address"`
		RequestID string `json:"request_id"`
	}
	readLogs := func() []logEntry {
		t.Helper()
		file, err := os.Open(cfg.LogFile)
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		if err != nil {
			t.Fatal(err)
		}
		defer file.Close()
		var entries []logEntry
		scan := bufio.NewScanner(file)
		for scan.Scan() {
			var entry logEntry
			if json.Unmarshal(scan.Bytes(), &entry) == nil {
				entries = append(entries, entry)
			}
		}
		if err := scan.Err(); err != nil {
			t.Fatal(err)
		}
		return entries
	}
	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()
	deadline := time.NewTimer(10 * time.Second)
	defer deadline.Stop()
	var address string
	for address == "" {
		for _, entry := range readLogs() {
			if entry.Message == "Clara Cloud listening" {
				address = entry.Address
				break
			}
		}
		if address != "" {
			break
		}
		select {
		case <-stopped:
			t.Fatalf("server stopped before listening: %v", serveErr)
		case <-deadline.C:
			t.Fatal("server did not start listening")
		case <-ticker.C:
		}
	}
	client := &http.Client{Timeout: 5 * time.Second}
	resp, err := client.Get("http://" + address + "/")
	if err != nil {
		t.Fatal(err)
	}
	_, err = io.Copy(io.Discard, resp.Body)
	resp.Body.Close()
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("GET / status = %d, error = %v", resp.StatusCode, err)
	}
	requestID := resp.Header.Get("X-Request-ID")
	if requestID == "" {
		t.Fatal("GET / returned no request ID")
	}
	cancel()
	select {
	case <-stopped:
		if serveErr != nil {
			t.Fatal(serveErr)
		}
	case <-time.After(15 * time.Second):
		t.Fatal("server did not shut down")
	}
	var requestLogged, workerStopped, serverStopped bool
	for _, entry := range readLogs() {
		requestLogged = requestLogged || entry.Level == "INFO" && entry.RequestID == requestID
		workerStopped = workerStopped || entry.Level == "DEBUG" && entry.Message == "worker stopped"
		serverStopped = serverStopped || entry.Message == "Clara Cloud stopped"
	}
	if !requestLogged || !workerStopped || !serverStopped {
		t.Fatalf("missing log records after shutdown: request=%t worker=%t server=%t", requestLogged, workerStopped, serverStopped)
	}
}

func TestAdminCommandOnlyPromotesExistingAccount(t *testing.T) {
	t.Chdir(t.TempDir())
	root := t.TempDir()
	t.Setenv("DATA_ROOT", root)
	ctx := context.Background()
	store, err := db.Open(ctx, root)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if err := testutil.Account(ctx, store, "owner", "owner@example.test"); err != nil {
		t.Fatal(err)
	}
	if err := run([]string{"admin", "unknown@example.test"}); !errors.Is(err, auth.ErrAccountMissing) {
		t.Fatalf("unknown account: %v", err)
	}
	for range 2 {
		if err := run([]string{"admin", "OWNER@example.test"}); err != nil {
			t.Fatal(err)
		}
	}
	var count, admins int
	if err := store.QueryRowContext(ctx, "SELECT count(*),sum(admin) FROM accounts").Scan(&count, &admins); err != nil || count != 1 || admins != 1 {
		t.Fatalf("accounts %d, administrators %d: %v", count, admins, err)
	}
}
