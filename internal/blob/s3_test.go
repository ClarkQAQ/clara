package blob

import (
	"clara-cloud/internal/testutil"
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"clara-cloud/internal/config"
	"clara-cloud/internal/db"
)

func TestS3CompatibleRoundTrip(t *testing.T) {
	t.Setenv("AWS_ACCESS_KEY_ID", "fixture-key")
	t.Setenv("AWS_SECRET_ACCESS_KEY", "fixture-secret")
	t.Setenv("AWS_SESSION_TOKEN", "")
	var mu sync.Mutex
	values := map[string][]byte{}
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.URL.Path, "/fixture/prefix/") || !strings.HasPrefix(r.Header.Get("Authorization"), "AWS4-HMAC-SHA256") {
			t.Errorf("unexpected object request: %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		mu.Lock()
		defer mu.Unlock()
		switch r.Method {
		case http.MethodGet:
			value, ok := values[r.URL.Path]
			if !ok {
				w.Header().Set("Content-Type", "application/xml")
				w.WriteHeader(http.StatusNotFound)
				_, _ = fmt.Fprint(w, "<Error><Code>NoSuchKey</Code></Error>")
				return
			}
			_, _ = w.Write(value)
		case http.MethodPut:
			value, err := io.ReadAll(r.Body)
			if err != nil {
				t.Error(err)
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			values[r.URL.Path] = value
			w.WriteHeader(http.StatusOK)
		case http.MethodDelete:
			delete(values, r.URL.Path)
			w.WriteHeader(http.StatusNoContent)
		default:
			w.WriteHeader(http.StatusMethodNotAllowed)
		}
	}))
	defer backend.Close()
	ctx := context.Background()
	cfg := config.Env{DataRoot: t.TempDir(), BlobBackend: "s3fs", S3Endpoint: backend.URL, S3Bucket: "fixture", S3Region: "us-east-1", S3Prefix: "prefix", MaxFileBytes: 1 << 20}
	database, err := db.Open(ctx, cfg.DataRoot)
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	if err := testutil.Account(ctx, database, "one", "one@test.local"); err != nil {
		t.Fatal(err)
	}
	store, err := New(ctx, database, cfg)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Write(ctx, "one", "/file", []byte("fixture"), 0600, false, false); err != nil {
		t.Fatal(err)
	}
	body, err := store.Read(ctx, "one", "/file")
	if err != nil || string(body) != "fixture" {
		t.Fatalf("read %q, %v", body, err)
	}
	if err := store.Remove(ctx, "one", "/file", false); err != nil {
		t.Fatal(err)
	}
	if err := store.ClearTrash(ctx, "one"); err != nil {
		t.Fatal(err)
	}
	if err := store.CleanUnreferenced(ctx, time.Now().Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(values) != 0 {
		t.Fatal("object remained after GC")
	}
}
