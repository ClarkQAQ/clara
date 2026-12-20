package blob

import (
	"errors"
	"io/fs"
	"testing"
)

func TestSharedMemoryFollowsRealTreeAndRestore(t *testing.T) {
	store, _ := testLibrary(t, 0)
	ctx := t.Context()
	folder, err := store.CreateLibraryNode(ctx, "one", "folder", "archive", "root")
	if err != nil {
		t.Fatal(err)
	}
	acceptTestShareLink(t, ctx, store, createTestShareLink(t, ctx, store, folder.ID, ShareEditor))
	first, err := store.CreateLibraryMemory(ctx, "two", folder.ID, LibraryMemoryFields{Title: "note", Markdown: "shared"})
	if err != nil || first.Entry.Path != "/archive/note.md" {
		t.Fatal(first, err)
	}
	other, err := store.CreateLibraryMemory(ctx, "one", "root", LibraryMemoryFields{Title: "note", Markdown: "private"})
	if err != nil {
		t.Fatal(err)
	}
	if err = store.Remove(ctx, "one", folder.Path, true); err != nil {
		t.Fatal(err)
	}
	if _, err = store.GetLibraryMemory(ctx, "two", first.Entry.ID); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("trashed memory: %v", err)
	}
	trash, err := store.ListTrash(ctx, "one", "", 10)
	if err != nil || len(trash) != 1 {
		t.Fatal(trash, err)
	}
	if err = store.RestoreTrash(ctx, "one", trash[0].ID); err != nil {
		t.Fatal(err)
	}
	for id, body := range map[string]string{first.Entry.ID: "shared", other.Entry.ID: "private"} {
		doc, err := store.GetLibraryMemory(ctx, "one", id)
		if err != nil || doc.Markdown != body {
			t.Fatal(doc, err)
		}
	}
}
