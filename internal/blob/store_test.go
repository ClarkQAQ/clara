package blob

import (
	"clara-cloud/internal/testutil"
	"context"
	"io/fs"
	"sync"
	"testing"
	"time"

	"clara-cloud/internal/config"
	"clara-cloud/internal/db"
)

func TestDedupAndCleanup(t *testing.T) {
	ctx := context.Background()
	cfg := config.Env{DataRoot: t.TempDir(), BlobBackend: "localfs", MaxFileBytes: 1 << 20}
	database, err := db.Open(ctx, cfg.DataRoot)
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	store, err := New(ctx, database, cfg)
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"a", "b"} {
		if err := testutil.Account(ctx, database, id, id+"@test.local"); err != nil {
			t.Fatal(err)
		}
	}
	var group sync.WaitGroup
	for _, id := range []string{"a", "b"} {
		group.Go(func() {
			if err := store.Write(ctx, id, "/a", []byte("shared"), 0600, true, false); err != nil {
				t.Error(err)
			}
		})
	}
	group.Wait()
	count := func() int {
		var n int
		if err := database.For(db.Files).QueryRowContext(ctx, "SELECT count(*) FROM blobs").Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	if count() != 1 {
		t.Fatal("expected one physical blob")
	}
	if err := store.Remove(ctx, "a", "/a", false); err != nil {
		t.Fatal(err)
	}
	if err := store.CleanUnreferenced(ctx, time.Now().Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	if count() != 1 {
		t.Fatal("shared blob was removed")
	}
	if _, err := store.Read(ctx, "a", "/a"); err != fs.ErrNotExist {
		t.Fatalf("unexpected access after unlink: %v", err)
	}
	if err := store.Remove(ctx, "b", "/a", false); err != nil {
		t.Fatal(err)
	}
	if err := store.CleanUnreferenced(ctx, time.Now().Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	if count() != 1 {
		t.Fatal("trash did not retain the shared blob")
	}
	for _, id := range []string{"a", "b"} {
		if err := store.ClearTrash(ctx, id); err != nil {
			t.Fatal(err)
		}
	}
	if err := store.CleanUnreferenced(ctx, time.Now().Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	if count() != 0 {
		t.Fatal("unreferenced blob was not removed")
	}
}
