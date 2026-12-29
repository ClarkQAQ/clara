package blob

import (
	"bytes"
	"context"
	"errors"
	"io"
	"io/fs"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	cachepolicy "clara/internal/cache"
)

type countingBlobBackend struct {
	backend
	opens atomic.Int64
}

func (b *countingBlobBackend) open(ctx context.Context, key string) (io.ReadCloser, error) {
	b.opens.Add(1)
	return b.backend.open(ctx, key)
}

func blobCacheFixture(t *testing.T) (*Store, *countingBlobBackend) {
	t.Helper()
	store, _ := testLibrary(t, 0)
	backend := &countingBlobBackend{backend: store.backend}
	store.backend = backend
	return store, backend
}

func TestBlobCacheReusesVerifiedSmallContent(t *testing.T) {
	store, backend := blobCacheFixture(t)
	ctx := t.Context()
	data := []byte("shared content")
	if err := store.Write(ctx, "one", "/secret", data, 0600, false, false); err != nil {
		t.Fatal(err)
	}
	if err := store.Write(ctx, "two", "/copy", data, 0600, false, false); err != nil {
		t.Fatal(err)
	}
	before := backend.opens.Load()
	body, revision, err := store.ReadVersion(ctx, "one", "/secret")
	if err != nil || !bytes.Equal(body, data) {
		t.Fatalf("first read = %q, %v", body, err)
	}
	body[0] = 'X'
	if _, err := store.Read(ctx, "two", "/secret"); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("unowned path lookup = %v", err)
	}
	content, err := store.DownloadMetadata(ctx, "two", "/copy")
	if err != nil {
		t.Fatal(err)
	}
	if body, err := store.ReadDownload(ctx, content); err != nil || !bytes.Equal(body, data) {
		t.Fatalf("buffered download = %q, %v", body, err)
	}
	if got := backend.opens.Load() - before; got != 1 {
		t.Fatalf("backend reads after equal content in both accounts = %d, want 1", got)
	}
	if err := store.WriteIfMatch(ctx, "one", "/secret", []byte("replacement"), 0600, false, revision); err != nil {
		t.Fatal(err)
	}
	if body, updated, err := store.ReadChanged(ctx, "one", "/secret", revision); err != nil || updated == revision || string(body) != "replacement" {
		t.Fatalf("updated file = %q, %q, %v", body, updated, err)
	}
	if body, err := store.Read(ctx, "two", "/copy"); err != nil || !bytes.Equal(body, data) {
		t.Fatalf("other account's copy = %q, %v", body, err)
	}
}

func TestBlobCacheSkipsLargeAndCorruptedObjects(t *testing.T) {
	store, backend := blobCacheFixture(t)
	ctx := t.Context()
	large := bytes.Repeat([]byte{'x'}, cachepolicy.BlobObjectMaxBytes+1)
	if err := store.Write(ctx, "one", "/large", large, 0600, false, false); err != nil {
		t.Fatal(err)
	}
	before := backend.opens.Load()
	for range 2 {
		if body, err := store.Read(ctx, "one", "/large"); err != nil || !bytes.Equal(body, large) {
			t.Fatalf("large file length = %d, error = %v", len(body), err)
		}
	}
	if got := backend.opens.Load() - before; got != 2 {
		t.Fatalf("backend large reads = %d, want 2", got)
	}
	data := []byte("original")
	if err := store.Write(ctx, "one", "/corrupt", data, 0600, false, false); err != nil {
		t.Fatal(err)
	}
	content, err := store.DownloadMetadata(ctx, "one", "/corrupt")
	if err != nil {
		t.Fatal(err)
	}
	if err := backend.put(ctx, content.Revision, []byte("modified")); err != nil {
		t.Fatal(err)
	}
	before = backend.opens.Load()
	for range 2 {
		if _, err := store.ReadDownload(ctx, content); err == nil {
			t.Fatal("corrupted object read succeeded")
		}
	}
	if got := backend.opens.Load() - before; got != 2 {
		t.Fatalf("backend reads of corrupted storage = %d, want 2", got)
	}
	if err := backend.put(ctx, content.Revision, data); err != nil {
		t.Fatal(err)
	}
	if body, err := store.ReadDownload(ctx, content); err != nil || !bytes.Equal(body, data) {
		t.Fatalf("restored object = %q, %v", body, err)
	}
	wrongMetadata := content
	wrongMetadata.checksum++
	if _, err := store.ReadDownload(ctx, wrongMetadata); err == nil {
		t.Fatal("cached bytes bypassed checksum metadata")
	}
	if got := backend.opens.Load() - before; got != 4 {
		t.Fatalf("backend reads after checksum mismatch = %d, want 4", got)
	}
}

func TestRulesReadBackingObjectWithWarmBlobCache(t *testing.T) {
	store, backend := blobCacheFixture(t)
	ctx := t.Context()
	data := []byte("rules")
	const ordinary = "/ordinary.txt"
	rules := []string{"/project/AGENTS.md", "/project/AGENTS.override.md"}
	for _, name := range append([]string{ordinary}, rules...) {
		if err := store.Write(ctx, "one", name, data, 0600, true, false); err != nil {
			t.Fatal(err)
		}
	}
	_, digest, err := store.ReadVersion(ctx, "one", ordinary)
	if err != nil {
		t.Fatal(err)
	}
	if err := backend.remove(ctx, digest); err != nil {
		t.Fatal(err)
	}
	before := backend.opens.Load()
	for _, name := range rules {
		if _, err := store.Read(ctx, "one", name); err == nil || !strings.Contains(err.Error(), "stored content missing") {
			t.Fatalf("read %s with missing object = %v", name, err)
		}
	}
	if body, err := store.Read(ctx, "one", ordinary); err != nil || !bytes.Equal(body, data) {
		t.Fatalf("ordinary file with same cached digest = %q, %v", body, err)
	}
	if got := backend.opens.Load() - before; got != int64(len(rules)) {
		t.Fatalf("backend reads = %d, want %d", got, len(rules))
	}
}

func TestBlobCacheInvalidatesPhysicallyDeletedObjects(t *testing.T) {
	store, _ := blobCacheFixture(t)
	ctx := t.Context()
	if err := store.Write(ctx, "one", "/file", []byte("content"), 0600, false, false); err != nil {
		t.Fatal(err)
	}
	content, err := store.DownloadMetadata(ctx, "one", "/file")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.ReadDownload(ctx, content); err != nil {
		t.Fatal(err)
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
	if _, err := store.ReadDownload(ctx, content); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("physically deleted object = %v", err)
	}
}
