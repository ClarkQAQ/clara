package blob

import (
	"context"
	"crypto/sha512"
	"errors"
	"fmt"
	"io/fs"
	"sync"
	"testing"
	"time"

	"clara/ent/cloud/file"
	"clara/internal/config"
	"clara/internal/testutil"
	"clara/internal/testutil/billingfixture"
)

func TestFileLookupMiss(t *testing.T) {
	if !isFileLookupMiss(fs.ErrNotExist) {
		t.Fatal("missing file was not recognized")
	}
	if isFileLookupMiss(errors.Join(fs.ErrNotExist, errors.New("rollback failed"))) {
		t.Fatal("lookup miss masked a failed rollback")
	}
}

func TestFileRevisionMatchesContent(t *testing.T) {
	store, _ := testLibrary(t, 0)
	ctx := t.Context()
	payload := []byte("first version")
	if err := store.Write(ctx, "one", "/file.txt", payload, 0600, false, false); err != nil {
		t.Fatal(err)
	}
	revision := fmt.Sprintf("%x", sha512.Sum512(payload))
	if err := store.WriteIfMatch(ctx, "one", "/file.txt", []byte("second version"), 0600, false, revision); err != nil {
		t.Fatal(err)
	}
	if got, err := store.Revision(ctx, "one", "/file.txt"); err != nil || got != fmt.Sprintf("%x", sha512.Sum512([]byte("second version"))) {
		t.Fatalf("revision = %q, error = %v", got, err)
	}
}

func TestDedupAndCleanup(t *testing.T) {
	ctx := context.Background()
	cfg := config.Env{DataRoot: t.TempDir(), BlobBackend: "localfs", MaxFileBytes: 1 << 20}
	database := openBlobTestDB(t, cfg.DataRoot)
	billingfixture.Enable(t, database, 0)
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
		n, err := database.Blob.Query().Count(ctx)
		if err != nil {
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
	if _, err := store.Read(ctx, "a", "/a"); !errors.Is(err, fs.ErrNotExist) {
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

func TestOrdinaryPathsPreserveBytesAndRenameKeepsIDs(t *testing.T) {
	store, database := testLibrary(t, 0)
	ctx := t.Context()
	const root = "/\u65e5\u672c\u8a9e"
	const base = "\xffReport"
	name := root + "/" + base
	if err := store.Write(ctx, "one", name, []byte("body"), 0600, true, false); err != nil {
		t.Fatal(err)
	}
	if err := store.Write(ctx, "one", root+"/nested/child", []byte("nested"), 0600, true, false); err != nil {
		t.Fatal(err)
	}
	entries, err := store.List(ctx, "one", root)
	if err != nil || len(entries) != 2 || entries[0].Path != root+"/nested" || entries[1].Path != name {
		t.Fatalf("list: %+v %v", entries, err)
	}
	results, cursor, err := store.SearchFiles(ctx, "one", root, "\xffREPORT", "", 0)
	if err != nil || cursor != "" || len(results) != 1 || results[0].Path != name {
		t.Fatalf("search: %+v %v", results, err)
	}
	getID := func(path string) int64 {
		t.Helper()
		rowID, err := database.File.Query().Where(file.AccountIDEQ("one"), file.PathEQ([]byte(path))).OnlyID(ctx)
		if err != nil {
			t.Fatal(err)
		}
		return rowID
	}
	original := getID(name)
	if err := store.Rename(ctx, "one", root, "/renamed"); err != nil {
		t.Fatal(err)
	}
	name = "/renamed/" + base
	if current := getID(name); current != original {
		t.Fatalf("rename changed ID: %d -> %d", original, current)
	}
	if err := store.Remove(ctx, "one", name, false); err != nil {
		t.Fatal(err)
	}
	trash, err := store.ListTrash(ctx, "one", "", 10)
	if err != nil || len(trash) != 1 || trash[0].Path != name {
		t.Fatalf("trash: %+v %v", trash, err)
	}
	if err := store.RestoreTrash(ctx, "one", trash[0].ID); err != nil {
		t.Fatal(err)
	}
	if body, err := store.Read(ctx, "one", name); err != nil || string(body) != "body" {
		t.Fatalf("restored bytes: %q %v", body, err)
	}
}
