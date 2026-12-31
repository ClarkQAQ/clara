package main

import (
	"bufio"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"clara/ent/cloud/account"
	"clara/internal/config"
	"clara/internal/logging"
	"clara/internal/selected/account/cloud"
	store "clara/internal/store/cloud"
	"clara/internal/testutil"
)

func TestServerArgumentsBeforeConfiguration(t *testing.T) {
	t.Chdir(t.TempDir())
	t.Setenv("BLOB_GRACE", "0s")
	if err := run([]string{"server", "--help"}); err != nil {
		t.Fatalf("server help: %v", err)
	}
	for _, args := range [][]string{{"server", "--unknown"}, {"server", "--demo", "extra"}} {
		if err := run(args); err == nil || !strings.Contains(err.Error(), "usage: clara-cloud server [--demo]") {
			t.Fatalf("run(%q) = %v, want server usage error", args, err)
		}
	}
	for _, args := range [][]string{nil, {"server"}, {"server", "--demo"}} {
		if err := run(args); err == nil || !strings.Contains(err.Error(), "BLOB_GRACE") {
			t.Fatalf("run(%q) = %v, want configuration error", args, err)
		}
	}
}

func TestServeValidatesSecretsKeyBeforeCreatingDataDirectory(t *testing.T) {
	for _, test := range []struct {
		name, key, message string
	}{
		{"missing", "", "SECRETS_CONFIG_KEY is required"},
		{"invalid", "bad-key", "SECRETS_CONFIG_KEY must be a base64-encoded 32-byte key"},
	} {
		t.Run(test.name, func(t *testing.T) {
			root := filepath.Join(t.TempDir(), "data")
			err := serve(t.Context(), config.Env{DataRoot: root, SecretsConfigKey: test.key}, false)
			if err == nil || !strings.Contains(err.Error(), test.message) {
				t.Fatalf("serve returned %v, want %q", err, test.message)
			}
			if _, err := os.Stat(root); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("data directory was accessed before validating the key: %v", err)
			}
		})
	}
}

func TestServeRequiresBillingCurrencyBeforeCreatingDataDirectory(t *testing.T) {
	for _, currency := range []string{"", "   ", "CN", "12A"} {
		t.Run("currency="+currency, func(t *testing.T) {
			root := filepath.Join(t.TempDir(), "data")
			cfg := config.Env{DataRoot: root, SecretsConfigKey: base64.StdEncoding.EncodeToString(make([]byte, 32)), BillingCurrency: currency}
			err := serve(t.Context(), cfg, false)
			if err == nil || !strings.Contains(err.Error(), "BILLING_CURRENCY") {
				t.Fatalf("serve returned %v", err)
			}
			if _, err := os.Stat(root); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("data directory was accessed before validating currency: %v", err)
			}
		})
	}
}

func TestServeReleasesResourcesAfterListenFailure(t *testing.T) {
	cfg := config.Env{
		Listen: "127.0.0.1:65536", DataRoot: t.TempDir(), BlobBackend: "localfs",
		BillingCurrency: "CNY", SecretsConfigKey: base64.StdEncoding.EncodeToString(make([]byte, 32)),
	}
	for _, demo := range []bool{true, false} {
		err := serve(t.Context(), cfg, demo)
		if failure, ok := errors.AsType[*net.OpError](err); !ok || failure.Op != "listen" {
			t.Fatalf("startup stopped before listen (demo=%t): %v", demo, err)
		}
	}
}

func TestServeFlushesHTTPAndWorkerLogsOnShutdown(t *testing.T) {
	root := t.TempDir()
	webRoot := t.TempDir()
	if err := os.WriteFile(filepath.Join(webRoot, "index.html"), []byte("Clara"), 0600); err != nil {
		t.Fatal(err)
	}
	cfg := config.Env{
		Listen: "127.0.0.1:0", DataRoot: root, WebRoot: webRoot, BlobBackend: "localfs",
		BillingCurrency:  "CNY",
		SecretsConfigKey: base64.StdEncoding.EncodeToString(make([]byte, 32)),
		Debug:            true,
		LogFile:          filepath.Join(root, "clara.jsonl"),
	}
	const startupRequestID, startupRunID = "startup-request", "startup-run"
	startupCtx := logging.WithRequestID(t.Context(), startupRequestID)
	startupCtx = logging.WithRunID(startupCtx, startupRunID)
	ctx, cancel := context.WithCancel(startupCtx)
	var serveErr error
	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		serveErr = serve(ctx, cfg, false)
	}()
	t.Cleanup(func() {
		cancel()
		<-stopped
	})
	type logEntry struct {
		Level     string `json:"level"`
		Message   string `json:"msg"`
		Component string `json:"component"`
		Address   string `json:"address"`
		RequestID string `json:"request_id"`
		RunID     string `json:"run_id"`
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
			if entry.Message == "Clara server listening" {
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
	request, err := http.NewRequestWithContext(t.Context(), http.MethodGet, "http://"+address+"/", nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := client.Do(request)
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
	var requestLogged, workerStopped, serverStopped, entLogged bool
	for _, entry := range readLogs() {
		requestLogged = requestLogged || entry.Level == "INFO" && entry.RequestID == requestID
		workerStopped = workerStopped || entry.Level == "DEBUG" && entry.Message == "worker stopped"
		serverStopped = serverStopped || entry.Message == "Clara server stopped"
		if entry.Component == "ent" {
			if entry.Level != "DEBUG" {
				t.Fatalf("Ent log level = %q, want DEBUG", entry.Level)
			}
			fromStartup := entry.RequestID == startupRequestID && entry.RunID == startupRunID
			entLogged = entLogged || fromStartup && strings.Contains(entry.Message, "query=")
		}
	}
	if !requestLogged || !workerStopped || !serverStopped || !entLogged {
		t.Fatalf("missing log records after shutdown: request=%t worker=%t server=%t ent=%t", requestLogged, workerStopped, serverStopped, entLogged)
	}
	db, err := store.Open(t.Context(), store.Config{DataRoot: root})
	if err != nil {
		t.Fatalf("server did not create a WAL-enabled Ent database: %v", err)
	}
	defer db.Close()
	for _, name := range []string{"accounts", "conversations", "files", "devices", "routing", "requests", "audit"} {
		if _, err := os.Stat(filepath.Join(root, name+".sqlite3")); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("server created old split database %s: %v", name, err)
		}
	}
}

func TestAdminDoesNotCreateDatabase(t *testing.T) {
	t.Chdir(t.TempDir())
	root := filepath.Join(t.TempDir(), "unused")
	t.Setenv("DATA_ROOT", root)
	t.Setenv("DATABASE_URL", "")
	if err := run([]string{"admin", "someone@example.test"}); err == nil || !strings.Contains(err.Error(), "database not initialized") {
		t.Fatalf("unexpected error for empty database: %v", err)
	}
	if _, err := os.Stat(root); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("administrator command touched an uninitialized data directory: %v", err)
	}
}

func TestAdminCommandOnlyPromotesExistingAccount(t *testing.T) {
	t.Chdir(t.TempDir())
	root := t.TempDir()
	t.Setenv("DATA_ROOT", root)
	t.Setenv("DATABASE_URL", "")
	ctx := context.Background()
	store, err := testutil.Open(ctx, root)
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
	value, err := store.Account.Query().Where(account.EmailEQ("owner@example.test")).Only(ctx)
	if err != nil || !value.Admin {
		t.Fatalf("existing account not promoted: %v", err)
	}
}
