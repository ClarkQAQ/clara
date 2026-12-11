package blob

import (
	"cmp"
	"errors"
	"fmt"
	"io/fs"
	"slices"
	"strings"
	"testing"

	"clara/internal/db/ent/conversation"
	"clara/internal/db/ent/file"
)

func TestLibraryRecommendationPagination(t *testing.T) {
	s, db := testLibrary(t, 0)
	ctx := t.Context()
	type rankedEntry struct {
		id, openedAt, favorite, modifiedAt int64
		publicID                           string
	}
	var ranked []rankedEntry
	for i := int64(1); i <= 109; i++ {
		entry := rankedEntry{id: i, modifiedAt: 20 + i%3}
		switch {
		case i <= 52:
			entry.openedAt = 20 + i%2
			entry.favorite = i % 2
			entry.modifiedAt = 10
		case i <= 104:
			entry.favorite = 1
		}
		name := fmt.Sprintf("file-%03d.txt", i)
		row, err := db.File.Create().SetID(i).SetAccountID("one").SetLibraryKind("text").SetLibraryName(name).
			SetPath([]byte("/" + name)).SetMode(0644).SetModifiedAt(entry.modifiedAt).Save(ctx)
		if err != nil {
			t.Fatal(err)
		}
		entry.publicID = row.PublicID
		if entry.openedAt > 0 || entry.favorite > 0 {
			if err := db.LibraryBookmark.Create().SetAccountID("one").SetNodeID(i).
				SetOpenedAt(entry.openedAt).SetFavorite(entry.favorite > 0).Exec(ctx); err != nil {
				t.Fatal(err)
			}
		}
		ranked = append(ranked, entry)
	}
	slices.SortFunc(ranked, func(a, b rankedEntry) int {
		return cmp.Or(cmp.Compare(b.openedAt, a.openedAt), cmp.Compare(b.favorite, a.favorite),
			cmp.Compare(b.modifiedAt, a.modifiedAt), cmp.Compare(b.id, a.id))
	})
	var want, got []string
	for _, entry := range ranked {
		want = append(want, entry.publicID)
	}
	filter := LibraryFilter{View: "recommended"}
	for pageIndex, size := range []int{50, 50, 9} {
		page, err := s.LibraryList(ctx, "one", filter)
		if err != nil {
			t.Fatal(err)
		}
		if len(page.Entries) != size || (page.NextCursor != "") != (pageIndex < 2) {
			t.Fatalf("page %d has %d entries and cursor %q", pageIndex+1, len(page.Entries), page.NextCursor)
		}
		for _, entry := range page.Entries {
			got = append(got, entry.ID)
		}
		filter.Cursor = page.NextCursor
		if pageIndex == 0 {
			if _, err := s.LibraryList(ctx, "two", filter); !errors.Is(err, fs.ErrInvalid) {
				t.Fatalf("cursor reuse across accounts: %v", err)
			}
			if _, err := s.LibraryList(ctx, "one", LibraryFilter{View: "all", Cursor: filter.Cursor}); !errors.Is(err, fs.ErrInvalid) {
				t.Fatalf("cursor reuse across filters: %v", err)
			}
		}
	}
	if !slices.Equal(got, want) {
		t.Fatalf("page order = %v, want %v", got, want)
	}
}

func TestLibraryTreeFiltersAndHiddenUpload(t *testing.T) {
	s, _ := testLibrary(t, 0)
	ctx := t.Context()
	folder, err := s.CreateLibraryNode(ctx, "one", "folder", "Projects", "root")
	if err != nil {
		t.Fatal(err)
	}
	pack, err := s.CreateLibraryNode(ctx, "one", "skill_pack", "Writing", folder.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Write(ctx, "one", "/Projects/notes.txt", []byte("meeting notes"), 0644, false, false); err != nil {
		t.Fatal(err)
	}
	note, err := s.LocateLibraryEntry(ctx, "one", LibraryLocator{Path: "/Projects/notes.txt"})
	if err != nil {
		t.Fatal(err)
	}
	list := func(actor string, f LibraryFilter) []string {
		t.Helper()
		r, err := s.LibraryList(ctx, actor, f)
		if err != nil {
			t.Fatal(err)
		}
		var ids []string
		for _, i := range r.Entries {
			ids = append(ids, i.ID)
		}
		return ids
	}
	if actual := list("one", LibraryFilter{}); !slices.Equal(actual, []string{folder.ID}) {
		t.Fatal(actual)
	}
	got := list("one", LibraryFilter{ParentID: folder.ID})
	if !slices.Contains(got, pack.ID) || !slices.Contains(got, note.ID) {
		t.Fatal(got)
	}
	if got := list("one", LibraryFilter{Query: "meeting"}); !slices.Equal(got, []string{note.ID}) {
		t.Fatal(got)
	}
	if got := list("one", LibraryFilter{Kind: "skill_pack"}); !slices.Equal(got, []string{pack.ID}) {
		t.Fatal(got)
	}
	yes := true
	if err := s.LibraryMark(ctx, "one", note.ID, &yes); err != nil {
		t.Fatal(err)
	}
	if got := list("one", LibraryFilter{View: "favorites"}); !slices.Equal(got, []string{note.ID}) {
		t.Fatal(got)
	}
	if got := list("one", LibraryFilter{View: "recommended"}); len(got) != 3 {
		t.Fatal(got)
	}
	draft, _, err := s.CreateChatUpload(ctx, "one", "fixture", "photo.txt", strings.NewReader("private draft"))
	if err != nil {
		t.Fatal(err)
	}
	if got := list("one", LibraryFilter{Query: "private draft"}); len(got) != 0 {
		t.Fatal(got)
	}
	view, err := s.LocateLibraryEntry(ctx, "one", LibraryLocator{ID: draft.ID})
	if err != nil || !view.Hidden {
		t.Fatalf("%+v %v", view, err)
	}
	_, err = s.LibraryContent(ctx, "one", draft.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.LibraryContent(ctx, "two", draft.ID); !errors.Is(err, fs.ErrNotExist) {
		t.Fatal(err)
	}
	if _, err = s.Stat(ctx, "one", "/photo.txt"); !errors.Is(err, fs.ErrNotExist) {
		t.Fatal(err)
	}
	newName := "draft.txt"
	root := "root"
	if _, err = s.UpdateLibraryNode(ctx, "one", note.ID, &newName, &root); err != nil {
		t.Fatal(err)
	}
	current, err := s.LibraryEntry(ctx, "one", note.ID)
	if err != nil || current.Path != "/draft.txt" || current.ParentID != "root" || !current.Favorite {
		t.Fatalf("%+v %v", current, err)
	}
}

func TestLibrarySkillAtomicEditingAndSharing(t *testing.T) {
	s, db := testLibrary(t, 0)
	ctx := t.Context()
	pack, err := s.CreatePack(ctx, "one", SkillPacks, "Writing")
	if err != nil {
		t.Fatal(err)
	}
	err = s.ReplacePackTrees(ctx, "one", pack.ID, []TreeUpdate{{Root: "/working", Files: []TreeFile{{Path: "/SKILL.md", Mode: 0644, Body: []byte("+++\nname='Writer'\ndescription='Draft'\nlicense='MIT'\n+++\nInitial")}, {Path: "/snippets/demo", Mode: 0644, Body: []byte("x")}}}})
	if err != nil {
		t.Fatal(err)
	}
	entry, err := s.LocateLibraryEntry(ctx, "one", LibraryLocator{PackID: pack.ID, RelativePath: "/working"})
	if err != nil {
		t.Fatal(err)
	}
	read, err := s.GetLibrarySkill(ctx, "one", entry.ID)
	if err != nil || read.Name != "Writer" || read.Description != "Draft" || read.Body != "Initial" {
		t.Fatalf("%+v %v", read, err)
	}
	member := func(p string) int64 {
		t.Helper()
		id, err := db.File.Query().Where(filePath("/Writing/working/"+p), file.KindEQ(string(SkillPacks))).OnlyID(ctx)
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	old := member("snippets/demo")
	body := "Updated"
	desc := "Published"
	ed := SkillEdit{Revision: read.Revision, Body: &body, Description: &desc, Changes: []SkillFileChange{{Path: "snippets", To: "examples"}, {Path: "examples/demo", Text: &body}}}
	now, err := s.SaveLibrarySkill(ctx, "one", entry.ID, ed)
	if err != nil {
		t.Fatal(err)
	}
	if now.Revision == read.Revision || now.Description != desc || now.Body != body || member("examples/demo") != old {
		t.Fatal(now)
	}
	raw, _, err := s.PackReadVersion(ctx, "one", pack.ID, "/working/SKILL.md")
	if err != nil || !strings.Contains(string(raw), "MIT") {
		t.Fatalf("%s %v", raw, err)
	}
	if _, err = s.SaveLibrarySkill(ctx, "one", entry.ID, ed); !errors.Is(err, ErrVersionConflict) {
		t.Fatal(err)
	}
	ed = SkillEdit{Revision: now.Revision, Changes: []SkillFileChange{{Path: "examples/demo", Remove: true}, {Path: "../escape", Text: &body}}}
	if _, err = s.SaveLibrarySkill(ctx, "one", entry.ID, ed); !errors.Is(err, fs.ErrInvalid) || member("examples/demo") != old {
		t.Fatal(err)
	}
	acceptTestShareLink(t, ctx, s, createTestShareLink(t, ctx, s, pack.ID, ShareViewer))
	shared, err := s.LibraryEntry(ctx, "two", entry.ID)
	if err != nil || shared.ShareID != pack.ID || shared.Role != ShareViewer {
		t.Fatalf("%+v %v", shared, err)
	}
	if _, err = s.SaveLibrarySkill(ctx, "two", entry.ID, SkillEdit{Revision: now.Revision}); !errors.Is(err, fs.ErrPermission) {
		t.Fatal(err)
	}
	if got, err := s.LibraryNotifications(ctx, "two", false); err != nil || len(got) == 0 || got[0].Read {
		t.Fatalf("%v %v", got, err)
	}
	if _, err := s.LibraryNotifications(ctx, "two", true); err != nil {
		t.Fatal(err)
	}
	if got, err := s.LibraryNotifications(ctx, "two", false); err != nil || !got[0].Read {
		t.Fatalf("%v %v", got, err)
	}
}

func TestLibraryRecycleFolderWithPackageAndMemory(t *testing.T) {
	s, _ := testLibrary(t, 0)
	ctx := t.Context()
	folder, err := s.CreateLibraryNode(ctx, "one", "folder", "box", "root")
	if err != nil {
		t.Fatal(err)
	}
	pack, err := s.CreateLibraryNode(ctx, "one", "skill_pack", "package", folder.ID)
	if err != nil {
		t.Fatal(err)
	}
	skill, err := s.CreateLibrarySkill(ctx, "one", pack.ID, "helper")
	if err != nil {
		t.Fatal(err)
	}
	mem, err := s.CreateLibraryNode(ctx, "one", "memory", "notes", folder.ID)
	if err != nil {
		t.Fatal(err)
	}
	rev, err := s.LibraryContent(ctx, "one", mem.ID)
	if err != nil {
		t.Fatal(err)
	}
	newRev, err := s.WriteLibraryContent(ctx, "one", mem.ID, rev.Revision, strings.NewReader("Important thought"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.WriteLibraryContent(ctx, "one", mem.ID, rev.Revision, strings.NewReader("stale")); !errors.Is(err, ErrVersionConflict) {
		t.Fatal(err)
	}
	if err = s.RemoveLibraryNode(ctx, "one", folder.ID); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{folder.ID, mem.ID, pack.ID, skill.ID} {
		if _, err := s.LibraryEntry(ctx, "one", id); !errors.Is(err, fs.ErrNotExist) {
			t.Fatalf("deleted %s: %v", id, err)
		}
	}
	entries, err := s.ListTrash(ctx, "one", "", 10)
	if err != nil || len(entries) != 1 {
		t.Fatalf("%+v %v", entries, err)
	}
	if err = s.RestoreTrash(ctx, "one", entries[0].ID); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{mem.ID, pack.ID} {
		current, err := s.LibraryEntry(ctx, "one", id)
		if err != nil || current.ParentID != folder.ID {
			t.Fatalf("%+v %v", current, err)
		}
	}
	if _, err = s.GetLibrarySkill(ctx, "one", skill.ID); err != nil {
		t.Fatal(err)
	}
	content, err := s.LibraryContent(ctx, "one", mem.ID)
	if err != nil || content.Revision != newRev {
		t.Fatalf("%+v %v", content, err)
	}
}

func TestLibraryNestedFileSource(t *testing.T) {
	s, db := testLibrary(t, 0)
	ctx := t.Context()
	if err := s.Write(ctx, "one", "/work/upload.txt", []byte("user"), 0644, true, false); err != nil {
		t.Fatal(err)
	}
	chat, err := db.Conversation.Create().SetID("generating-chat").SetAccountID("one").SetKind(conversation.KindOrdinary).SetTitle("Output").SetUpdatedAt(1).Save(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.ChatWorkspace(chat.ID).Write(ctx, "one", "/work/output.txt", []byte("agent"), 0644, true, false); err != nil {
		t.Fatal(err)
	}
	for source, name := range map[string]string{"generated": "/work/output.txt", "uploaded": "/work/upload.txt"} {
		page, err := s.LibraryList(ctx, "one", LibraryFilter{Source: source})
		if err != nil || len(page.Entries) != 1 || page.Entries[0].Path != name || page.Entries[0].Source != source {
			t.Fatalf("%s: %+v %v", source, page, err)
		}
	}
}

func TestLibraryFileActionsAndStableBatchRecycle(t *testing.T) {
	s, _ := testLibrary(t, 0)
	ctx := t.Context()
	if err := s.Write(ctx, "one", "/docs/\xffnote.txt", []byte("draft"), 0644, true, false); err != nil {
		t.Fatal(err)
	}
	file, err := s.LocateLibraryEntry(ctx, "one", LibraryLocator{Path: "/docs/\xffnote.txt"})
	if err != nil || file.Name != "\uFFFDnote.txt" {
		t.Fatalf("%+v %v", file, err)
	}
	dir, err := s.LibraryEntry(ctx, "one", file.ParentID)
	if err != nil {
		t.Fatal(err)
	}
	copied, err := s.CopyLibraryNode(ctx, "one", dir.ID, "root", "archive")
	if err != nil || copied.ID == dir.ID {
		t.Fatalf("copied: %+v, %v", copied, err)
	}
	copiedFile, err := s.LocateLibraryEntry(ctx, "one", LibraryLocator{Path: "/archive/\xffnote.txt"})
	if err != nil || copiedFile.ParentID != copied.ID || copiedFile.ID == file.ID {
		t.Fatalf("copy child: %+v, %v", copiedFile, err)
	}
	if _, err := s.CreateLibraryNode(ctx, "one", "skill_pack", "Tools", dir.ID); err != nil {
		t.Fatal(err)
	}
	if err := s.LibraryActions(ctx, "one", &dir); err != nil || dir.CanCopy || !dir.CanMove {
		t.Fatalf("mixed folder: %+v, %v", dir, err)
	}
	if _, err := s.CopyLibraryNode(ctx, "one", dir.ID, "root", "partial"); !errors.Is(err, fs.ErrInvalid) {
		t.Fatalf("mixed copy: %v", err)
	}
	if err := s.Rename(ctx, "one", copiedFile.Path, "/archive/renamed"); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteFiles(ctx, "one", []DeleteFileTarget{{ID: file.ID}, {ID: copiedFile.ID}}); err != nil {
		t.Fatal(err)
	}
	items, err := s.ListTrash(ctx, "one", "", 10)
	if err != nil || len(items) != 2 {
		t.Fatalf("%+v %v", items, err)
	}
	for _, row := range items {
		if err := s.RestoreTrash(ctx, "one", row.ID); err != nil {
			t.Fatal(err)
		}
	}
	for id, expected := range map[string]string{file.ID: "/docs/\xffnote.txt", copiedFile.ID: "/archive/renamed"} {
		restored, err := s.LibraryEntry(ctx, "one", id)
		if err != nil || restored.Path != expected {
			t.Fatalf("%+v %v", restored, err)
		}
	}
}
