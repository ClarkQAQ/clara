package blob

import (
	"errors"
	"io/fs"
	"testing"

	ent "clara/ent/cloud"
	"clara/internal/selected/settings/cloud"
)

func TestTransferTreeCopiesAndReplacesAtomically(t *testing.T) {
	ctx := t.Context()
	store, _ := testLibrary(t, 0)
	for name, body := range map[string]string{"/source/child/a.txt": "fresh", "/dest/old.txt": "old"} {
		if err := store.Write(ctx, "one", name, []byte(body), 0600, true, false); err != nil {
			t.Fatal(err)
		}
	}
	for _, move := range []bool{true, false} {
		if err := store.TransferTree(ctx, "one", "/source", "/dest", TreeTransfer{Move: move}); !errors.Is(err, fs.ErrExist) {
			t.Fatalf("expected conflict, got %v", err)
		}
		if err := store.TransferTree(ctx, "one", "/source", "/source", TreeTransfer{Move: move, Overwrite: true}); !errors.Is(err, fs.ErrExist) {
			t.Fatalf("same path: %v", err)
		}
		if err := store.TransferTree(ctx, "one", "/source", "/dest/old.txt", TreeTransfer{Move: move, Overwrite: true}); !errors.Is(err, fs.ErrInvalid) {
			t.Fatalf("type mismatch: %v", err)
		}
	}
	if err := store.TransferTree(ctx, "one", "/source", "/dest", TreeTransfer{Overwrite: true}); err != nil {
		t.Fatal(err)
	}
	if _, err := store.PrepareTransferSource(ctx, "one", "/dest"); err != nil {
		t.Fatalf("invalid copied tree: %v", err)
	}
	if _, err := store.Stat(ctx, "one", "/dest/old.txt"); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("left stale file: %v", err)
	}
	src, err := store.Stat(ctx, "one", "/source/child/a.txt")
	if err != nil {
		t.Fatal(err)
	}
	dst, err := store.Stat(ctx, "one", "/dest/child/a.txt")
	if err != nil || dst.ID == src.ID {
		t.Fatalf("copied entry=%+v, err=%v", dst, err)
	}
	if err := store.TransferTree(ctx, "one", "/source", "/new/parent/target", TreeTransfer{Move: true}); err != nil {
		t.Fatal(err)
	}
	moved, err := store.Stat(ctx, "one", "/new/parent/target/child/a.txt")
	if err != nil || moved.ID != src.ID {
		t.Fatalf("moved entry=%+v, err=%v", moved, err)
	}
	if body, err := store.Read(ctx, "one", "/dest/child/a.txt"); err != nil || string(body) != "fresh" {
		t.Fatalf("copied file=%q, err=%v", body, err)
	}
	if items, err := store.ListTrash(ctx, "one", "", 10); err != nil || len(items) != 1 || items[0].Path != "/dest" {
		t.Fatalf("trash=%+v, err=%v", items, err)
	}
}

func TestTransferRemovalRejectsChanges(t *testing.T) {
	ctx := t.Context()
	store, _ := testLibrary(t, 0)
	if err := store.Write(ctx, "one", "/src/a", []byte("before"), 0600, true, false); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"/src/a", "/src/b"} {
		source, err := store.PrepareTransferSource(ctx, "one", "/src")
		if err != nil {
			t.Fatal(err)
		}
		if err := store.Write(ctx, "one", name, []byte("edited"), 0600, true, true); err != nil {
			t.Fatal(err)
		}
		if err := source.Check(ctx); !errors.Is(err, ErrVersionConflict) {
			t.Fatalf("validated changed tree: %v", err)
		}
		if err := source.Remove(ctx); !errors.Is(err, ErrVersionConflict) {
			t.Fatalf("removed changed tree: %v", err)
		}
		if body, err := store.Read(ctx, "one", name); err != nil || string(body) != "edited" {
			t.Fatalf("changed file=%q, err=%v", body, err)
		}
	}
}

func TestTransferRemovalDetectsReplacementAndModeChanges(t *testing.T) {
	ctx := t.Context()
	store, _ := testLibrary(t, 0)
	const name = "/file"
	write := func() {
		t.Helper()
		if err := store.Write(ctx, "one", name, []byte("body"), 0600, false, false); err != nil {
			t.Fatal(err)
		}
	}
	write()
	for _, change := range []string{"replace", "mode"} {
		snapshot, err := store.PrepareTransferSource(ctx, "one", name)
		if err != nil {
			t.Fatal(err)
		}
		if err := snapshot.Check(ctx); err != nil {
			t.Fatal(err)
		}
		mode := snapshot.Root().Mode
		if change == "replace" {
			if err := store.Remove(ctx, "one", name, false); err != nil {
				t.Fatal(err)
			}
			write()
		} else {
			mode = 0644
		}
		modified := snapshot.Root().Modified
		if err := store.SetMetadata(ctx, "one", name, &mode, &modified); err != nil {
			t.Fatal(err)
		}
		if err := snapshot.Remove(ctx); !errors.Is(err, ErrVersionConflict) {
			t.Fatalf("%s: cleanup of changed source: %v", change, err)
		}
		if _, err := store.Stat(ctx, "one", name); err != nil {
			t.Fatal(err)
		}
	}
}

func TestTransferOnlySniffsAmbiguousObjectsOnce(t *testing.T) {
	ctx := t.Context()
	store, db := testLibrary(t, 0)
	body := make([]byte, 8192)
	copy(body, "%PDF-1.7")
	for _, name := range []string{"/src/first", "/src/duplicate", "/src/tiny"} {
		data := body
		if name == "/src/tiny" {
			data = body[:128]
		}
		if err := store.Write(ctx, "one", name, data, 0600, true, false); err != nil {
			t.Fatal(err)
		}
	}
	cfg := runtimesettings.Defaults()
	cfg.Storage.MaxFileBytes = 128
	cfg.Overrides.PDFBytes = int64(len(body))
	settings, err := runtimesettings.OpenWithDefaults(ctx, db, cfg)
	if err != nil {
		t.Fatal(err)
	}
	store.UseRuntimeSettings(settings)
	counter := &rangeBackend{countingBlobBackend: &countingBlobBackend{backend: store.backend}}
	store.backend = counter
	if err := store.TransferTree(ctx, "one", "/src", "/dst", TreeTransfer{}); err != nil {
		t.Fatal(err)
	}
	if counter.requested != 512 || counter.opens.Load() != 0 {
		t.Fatalf("prefix bytes=%d, full reads=%d", counter.requested, counter.opens.Load())
	}
}

func TestRemovalRollsBackOnUnexpectedDescendant(t *testing.T) {
	ctx := t.Context()
	store, _ := testLibrary(t, 0)
	if err := store.Write(ctx, "one", "/src/file", []byte("keep"), 0600, true, false); err != nil {
		t.Fatal(err)
	}
	err := store.writeAccount(ctx, "one", false, func(tx *ent.Tx) error {
		entries, err := store.subtreeFiles(ctx, tx.Client(), "one", "/src")
		if err != nil {
			return err
		}
		if err := store.createDirectory(ctx, tx, "one", "/src/late", 0700); err != nil {
			return err
		}
		return store.removeEntries(ctx, tx, "one", entries[0].Entry, entries)
	})
	if !errors.Is(err, ErrVersionConflict) {
		t.Fatalf("unverified entry removed: %v", err)
	}
	if body, err := store.Read(ctx, "one", "/src/file"); err != nil || string(body) != "keep" {
		t.Fatalf("lost source: %q, %v", body, err)
	}
	if trash, err := store.ListTrash(ctx, "one", "", 10); err != nil || len(trash) != 0 {
		t.Fatalf("unexpected trash: %+v, %v", trash, err)
	}
}
