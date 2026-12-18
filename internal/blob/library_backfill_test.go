package blob

import (
	"slices"
	"strings"
	"testing"

	"clara/internal/db/ent/file"
)

func TestBackfillLibraryCatalog(t *testing.T) {
	s, db := testLibrary(t, 0)
	ctx := t.Context()
	const path = "/archive/notes.txt"
	if err := s.Write(ctx, "one", path, []byte("Project reference text"), 0600, true, false); err != nil {
		t.Fatal(err)
	}
	note, err := s.LocateLibraryEntry(ctx, "one", LibraryLocator{Path: path})
	if err != nil {
		t.Fatal(err)
	}
	folder, err := s.LibraryEntry(ctx, "one", note.ParentID)
	if err != nil {
		t.Fatal(err)
	}
	pack, err := s.CreateLibraryNode(ctx, "one", "skill_pack", "Research", "root")
	if err != nil {
		t.Fatal(err)
	}
	skill, err := s.CreateLibrarySkill(ctx, "one", pack.ID, "analyst")
	if err != nil {
		t.Fatal(err)
	}
	for _, item := range []LibraryEntry{folder, note, pack, skill} {
		id, err := ResolveFileID(ctx, db.Client, item.ID)
		if err != nil {
			t.Fatal(err)
		}
		if err := db.File.UpdateOneID(id).SetLibraryKind("").SetLibraryName("").SetLibrarySource("").
			SetLibraryParentID(0).SetCreatedAt(0).Exec(ctx); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.Write(ctx, "one", "/.agents/hidden.txt", []byte("private"), 0600, true, false); err != nil {
		t.Fatal(err)
	}
	hidden, _, err := s.CreateChatUpload(ctx, "one", "draft", "draft.txt", strings.NewReader("not public"))
	if err != nil {
		t.Fatal(err)
	}
	if err := db.File.Update().ClearLibrarySortKey().Exec(ctx); err != nil {
		t.Fatal(err)
	}
	acceptTestShareLink(t, ctx, s, createTestShareLink(t, ctx, s, folder.ID, ShareViewer))
	for range 2 {
		if err := s.BackfillLibraryCatalog(ctx); err != nil {
			t.Fatal(err)
		}
	}
	if unkeyed, err := db.File.Query().Where(file.LibraryKindNEQ(""), file.LibrarySortKeyIsNil()).Count(ctx); err != nil || unkeyed != 0 {
		t.Fatalf("missing sort keys after backfill: %d, %v", unkeyed, err)
	}
	for _, want := range []LibraryEntry{note, folder, pack, skill} {
		got, err := s.LibraryEntry(ctx, "one", want.ID)
		if err != nil || got.ID != want.ID || got.Path != want.Path || got.ParentID != want.ParentID || got.Kind != want.Kind ||
			got.Name != want.Name || got.Source != want.Source || got.CreatedAt != want.ModifiedAt {
			t.Fatalf("backfill %s: got %+v, %v, want %+v", want.Name, got, err, want)
		}
	}
	if data, err := s.Read(ctx, "one", path); err != nil || string(data) != "Project reference text" {
		t.Fatalf("content: %q, %v", data, err)
	}
	shared, err := s.LibraryList(ctx, "two", LibraryFilter{Category: "documents", Query: "archive", Owner: "shared"})
	if err != nil || len(shared.Entries) != 1 || shared.Entries[0].ID != note.ID || shared.Entries[0].Role != ShareViewer {
		t.Fatalf("shared search: %+v, %v", shared, err)
	}
	page, err := s.LibraryList(ctx, "one", LibraryFilter{Category: "all", Owner: "mine", Sort: "natural"})
	if err != nil || slices.ContainsFunc(page.Entries, func(node LibraryEntry) bool {
		return node.ID == hidden.ID || node.Scope == SkillPacks && node.Kind != "skill_pack" || strings.HasPrefix(node.Path, "/.agents")
	}) {
		t.Fatalf("internal files surfaced: %+v, %v", page, err)
	}
	if count, err := db.File.Query().Where(file.AccountIDEQ("one"), file.LibraryKindEQ(""), file.KindEQ(string(SkillPacks))).Count(ctx); err != nil || count != 1 {
		t.Fatalf("unlisted skill members: %d, %v", count, err)
	}
}
