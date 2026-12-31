package blob

import (
	"errors"
	"fmt"
	"io/fs"
	"testing"

	ent "clara/ent/cloud"
)

func TestCreateProjectFolderUsesUniqueRootAndRollsBack(t *testing.T) {
	store, database := testLibrary(t, 0)
	ctx := t.Context()
	if err := store.Write(ctx, "one", "/A-B-C-D", []byte("keep"), 0600, false, false); err != nil {
		t.Fatal(err)
	}
	if err := store.Mkdir(ctx, "one", "/A-B-C-D-2", 0755, false); err != nil {
		t.Fatal(err)
	}
	changes, stop := database.WatchStorage("one")
	defer stop()
	aborted := errors.New("abort")
	create := func(title, want string, result error) {
		t.Helper()
		err := database.Write(ctx, func(tx *ent.Tx) error {
			if _, err := database.LockAccount(ctx, tx, "one"); err != nil {
				return err
			}
			id, err := store.CreateProjectFolder(ctx, tx, "one", title)
			if err != nil {
				return err
			}
			folder, err := ProjectFolder(ctx, tx.Client(), "one", id)
			if err != nil {
				return err
			}
			if folder != want {
				return fmt.Errorf("folder %q: %q, want %q", title, folder, want)
			}
			return result
		})
		if !errors.Is(err, result) {
			t.Fatalf("transaction for %q: %v, want %v", title, err, result)
		}
	}
	const title = " A/B\\C\nD "
	const name = "/A-B-C-D-3"
	create(title, name, aborted)
	if _, err := store.Stat(ctx, "one", name); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("rolled-back directory exists: %v", err)
	}
	select {
	case <-changes:
		t.Fatal("rolled-back directory produced a storage notification")
	default:
	}
	create(title, name, nil)
	if entry, err := store.Stat(ctx, "one", name); err != nil || !entry.Mode.IsDir() || entry.ID == "" {
		t.Fatalf("committed directory: %+v, %v", entry, err)
	}
	select {
	case <-changes:
	default:
		t.Fatal("committed directory did not produce a storage notification")
	}
	if body, err := store.Read(ctx, "one", "/A-B-C-D"); err != nil || string(body) != "keep" {
		t.Fatalf("existing file changed: %q, %v", body, err)
	}
	create(".agents", "/.agents", nil)
	create("", "/Project", nil)
	create(".", "/Project-2", nil)
	create("..", "/Project-3", nil)
	create("  ", "/Project-4", nil)
}
