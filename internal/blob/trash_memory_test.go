package blob

import (
	"errors"
	"io/fs"
	"strings"
	"testing"
)

func TestRestoreFolderWithLegacyImportantMemory(t *testing.T) {
	for _, scenario := range []struct {
		name       string
		hasCurrent bool
		current    string
	}{
		{name: "recover missing memory"},
		{name: "keep current memory", hasCurrent: true, current: "current memory"},
		{name: "keep cleared memory", hasCurrent: true},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			store, db := testLibrary(t, 0)
			ctx := t.Context()
			const account = "one"
			const previous = "previous memory"
			folder, err := store.CreateLibraryNode(ctx, account, "folder", "archive", "root")
			if err != nil {
				t.Fatal(err)
			}
			folderID, err := ResolveFileID(ctx, db.Client, folder.ID)
			if err != nil {
				t.Fatal(err)
			}
			memory := store.Scope(Memory)
			oldRevision, err := memory.WriteStream(ctx, account, MemoryPath, strings.NewReader(previous), 0600, false, true, "")
			if err != nil {
				t.Fatal(err)
			}
			old, err := memory.findFile(ctx, db.Client, account, MemoryPath)
			if err != nil {
				t.Fatal(err)
			}
			// Reproduce a folder trashed when important memory was part of the library.
			if err := db.File.UpdateOneID(old.id).SetLibraryKind("memory").SetLibraryName("MEMORY.md").
				SetLibraryParentID(folderID).SetLibrarySource("created").Exec(ctx); err != nil {
				t.Fatal(err)
			}
			if err := store.RemoveLibraryNode(ctx, account, folder.ID); err != nil {
				t.Fatal(err)
			}
			trashed, err := store.ListTrash(ctx, account, "", 10)
			if err != nil || len(trashed) != 1 {
				t.Fatalf("legacy folder in trash: %+v, %v", trashed, err)
			}
			if _, err := memory.findFile(ctx, db.Client, account, MemoryPath); !errors.Is(err, fs.ErrNotExist) {
				t.Fatalf("important memory is still present: %v", err)
			}
			if err := db.Blob.UpdateOneID(oldRevision).SetTouchedAt(1).Exec(ctx); err != nil {
				t.Fatal(err)
			}

			wantBody, wantRevision, wantID := previous, oldRevision, old.ID
			if scenario.hasCurrent {
				wantBody = scenario.current
				wantRevision, err = memory.WriteStream(ctx, account, MemoryPath, strings.NewReader(wantBody), 0600, false, true, "")
				if err != nil {
					t.Fatal(err)
				}
				current, err := memory.Stat(ctx, account, MemoryPath)
				if err != nil {
					t.Fatal(err)
				}
				wantID = current.ID
			}
			if err := store.RestoreTrash(ctx, account, trashed[0].ID); err != nil {
				t.Fatal(err)
			}
			if err := store.RestoreTrash(ctx, account, trashed[0].ID); !errors.Is(err, fs.ErrNotExist) {
				t.Fatalf("retry after restore: %v", err)
			}
			if _, err := store.LibraryEntry(ctx, account, wantID); !errors.Is(err, fs.ErrNotExist) {
				t.Fatalf("important memory has a library entry: %v", err)
			}
			restored, err := memory.findFile(ctx, db.Client, account, MemoryPath)
			if err != nil || restored.ID != wantID || restored.libraryParentID != 0 || restored.librarySource != "" {
				t.Fatalf("restored memory metadata: %+v, %v", restored, err)
			}
			roots := []SearchRoot{{Account: account, Scope: Memory, Path: MemoryPath}}
			if hits, err := store.SearchNodes(ctx, account, roots, previous, "", 1); err != nil || len(hits.Hits) != 0 {
				t.Fatalf("restored memory body indexed: %+v, %v", hits, err)
			}
			if scenario.hasCurrent {
				object, err := db.Blob.Get(ctx, oldRevision)
				if err != nil || object.TouchedAt <= 1 {
					t.Fatalf("old object was not released: %+v, %v", object, err)
				}
			}
			if err := store.RemoveLibraryNode(ctx, account, folder.ID); err != nil {
				t.Fatal(err)
			}
			body, revision, err := memory.ReadVersion(ctx, account, MemoryPath)
			if err != nil || string(body) != wantBody || revision != wantRevision {
				t.Fatalf("memory after removing the restored library folder: %q (%s), %v", body, revision, err)
			}
		})
	}
}
