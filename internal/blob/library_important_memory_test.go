package blob

import (
	"errors"
	"io/fs"
	"slices"
	"testing"
)

func TestImportantMemoryIsOutsideLibraryCatalog(t *testing.T) {
	s, db := testLibrary(t, 0)
	ctx := t.Context()
	const account, body = "one", "private-memory-fixture"
	memory := s.Scope(Memory)
	if err := memory.Write(ctx, account, MemoryPath, []byte(body), 0600, false, true); err != nil {
		t.Fatal(err)
	}
	current, err := memory.DownloadMetadata(ctx, account, MemoryPath)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.LibraryContent(ctx, account, current.ID); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("new important memory is readable by library ID: %v", err)
	}
	if err := s.Write(ctx, account, MemoryPath, []byte("ordinary file"), 0600, false, false); err != nil {
		t.Fatal(err)
	}
	document, err := s.CreateLibraryMemory(ctx, account, "root", LibraryMemoryFields{Title: "A long-term memory", Markdown: "notes"})
	if err != nil {
		t.Fatal(err)
	}
	folder, err := s.CreateLibraryNode(ctx, account, "folder", "Old folder", "root")
	if err != nil {
		t.Fatal(err)
	}
	folderID, err := ResolveFileID(ctx, db.Client, folder.ID)
	if err != nil {
		t.Fatal(err)
	}
	legacyID, err := ResolveFileID(ctx, db.Client, current.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := db.File.UpdateOneID(legacyID).SetLibraryKind("memory").SetLibraryName("MEMORY.md").
		SetLibrarySource("created").SetLibraryParentID(folderID).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	if err := s.SetLibraryFavorite(ctx, account, current.ID, true); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := s.BackfillLibraryCatalog(ctx); err != nil {
			t.Fatal(err)
		}
	}
	row, err := db.File.Get(ctx, legacyID)
	if err != nil || row.LibraryKind != "" || row.LibraryParentID != 0 || row.LibraryName != "" || row.LibrarySource != "" {
		t.Fatalf("important memory catalog metadata: %+v, %v", row, err)
	}
	for _, filter := range []LibraryFilter{
		{Category: "all"}, {Category: "memory"}, {ParentID: folder.ID},
		{Sort: "natural"}, {View: "favorites"}, {Query: body},
	} {
		page, err := s.LibraryList(ctx, account, filter)
		if err != nil || slices.ContainsFunc(page.Entries, func(entry LibraryEntry) bool { return entry.ID == current.ID }) {
			t.Fatalf("important memory surfaced for %+v: %+v, %v", filter, page, err)
		}
	}
	if _, err := s.LocateLibraryEntry(ctx, account, LibraryLocator{ID: current.ID}); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("old important memory library URL: %v", err)
	}
	if item, err := s.LocateLibraryEntry(ctx, account, LibraryLocator{Path: MemoryPath}); err != nil || item.Scope != Space {
		t.Fatalf("ordinary file with the same name: %+v, %v", item, err)
	}
	if item, err := s.LibraryEntry(ctx, account, document.Entry.ID); err != nil || item.Scope != Index {
		t.Fatalf("long-term memory: %+v, %v", item, err)
	}
	if err := s.Remove(ctx, account, folder.Path, false); err != nil {
		t.Fatal(err)
	}
	if contents, revision, err := memory.ReadVersion(ctx, account, MemoryPath); err != nil || string(contents) != body || revision != current.Revision {
		t.Fatalf("important memory after folder removal: %q, %q, %v", contents, revision, err)
	}
	roots := []SearchRoot{{Account: account, Scope: Memory, Path: MemoryPath, Virtual: "/mnt/MEMORY.md"}}
	page, err := s.SearchNodes(ctx, account, roots, body, "", 10)
	if err != nil || len(page.Hits) != 0 {
		t.Fatalf("important memory body indexed: %+v, %v", page, err)
	}
	page, err = s.SearchNodes(ctx, account, roots, "MEMORY.md", "", 10)
	if err != nil || len(page.Hits) != 1 || page.Hits[0].Path != roots[0].Virtual || page.Hits[0].Name != "MEMORY.md" {
		t.Fatalf("agent search for important memory: %+v, %v", page, err)
	}
}
