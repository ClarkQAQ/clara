package blob

import (
	"cmp"
	"errors"
	"fmt"
	"io/fs"
	"slices"
	"strings"
	"testing"

	"clara/ent/cloud/conversation"
	"clara/ent/cloud/file"
)

func TestLibraryCreatorFollowsIdentity(t *testing.T) {
	s, db := testLibrary(t, 0)
	ctx := t.Context()
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	team, err := s.CreateLibraryNode(ctx, "one", "folder", "Team", "root")
	check(err)
	acceptTestShareLink(t, ctx, s, createTestShareLink(t, ctx, s, team.ID, ShareEditor))
	check(s.SharedMkdir(ctx, "two", team.ID, "/drafts", 0755, false))
	check(s.SharedWrite(ctx, "two", team.ID, "/drafts/sub/file.txt", []byte("first"), 0644, true, false, ""))
	check(s.Write(ctx, "one", "/Team/drafts/sub/file.txt", []byte("second"), 0644, false, true))
	check(s.Rename(ctx, "one", "/Team/drafts", "/Team/notes"))
	check(s.Copy(ctx, "one", "/Team/notes", "/Team/copy"))
	check(s.Remove(ctx, "one", "/Team/notes", true))
	trash, err := s.ListTrash(ctx, "one", "", 1)
	check(err)
	check(s.RestoreTrash(ctx, "one", trash[0].ID))
	check(s.RemoveMember(ctx, "one", team.ID, "two"))
	for dir, creator := range map[string]string{"notes": "two", "copy": "one"} {
		for _, suffix := range []string{"", "/sub", "/sub/file.txt"} {
			entry, err := s.LocateLibraryEntry(ctx, "one", LibraryLocator{Path: "/Team/" + dir + suffix})
			check(err)
			if entry.OwnerID != "one" || entry.OwnerName != "one" || entry.CreatorID != creator || entry.CreatorName != creator {
				t.Fatalf("unexpected creator for %s: %+v", entry.Path, entry)
			}
		}
	}
	legacy := db.File.Create().SetAccountID("one").SetPath([]byte("/legacy")).SetMediaClass("folder").
		SetMode(int64(fs.ModeDir | 0755)).SetModifiedAt(1).SaveX(ctx)
	entry, err := s.LibraryEntry(ctx, "one", legacy.PublicID)
	check(err)
	if entry.OwnerName != "one" || entry.CreatorID != "" || entry.CreatorName != "" {
		t.Fatalf("legacy entry attributed to an unverified creator: %+v", entry)
	}
	check(db.Account.DeleteOneID("two").Exec(ctx))
	entry, err = s.LocateLibraryEntry(ctx, "one", LibraryLocator{Path: "/Team/notes/sub/file.txt"})
	check(err)
	if entry.OwnerName != "one" || entry.CreatorID != "two" || entry.CreatorName != "" {
		t.Fatalf("deleted creator confused with missing attribution: %+v", entry)
	}
}

func TestLibrarySortPagination(t *testing.T) {
	s, db := testLibrary(t, 0)
	ctx := t.Context()
	type entry struct {
		id, number, modified int64
		publicID             string
	}
	var entries []entry
	for i := int64(1); i <= 109; i++ {
		item := entry{id: i, number: 110 - i, modified: i % 3}
		name := fmt.Sprintf("file-%d.txt", item.number)
		if item.number == 51 {
			item.number = 50
			name = "FILE-50.txt"
		}
		row, err := db.File.Create().SetID(i).SetAccountID("one").SetMediaClass("text").SetLibraryName(name).
			SetLibrarySortKey(librarySortKey(name)).SetPath([]byte("/" + name)).SetMode(0644).SetModifiedAt(item.modified).Save(ctx)
		if err != nil {
			t.Fatal(err)
		}
		item.publicID = row.PublicID
		entries = append(entries, item)
	}
	for _, order := range []string{"modified", "natural"} {
		t.Run(order, func(t *testing.T) {
			slices.SortFunc(entries, func(a, b entry) int {
				if order == "natural" {
					return cmp.Or(cmp.Compare(a.number, b.number), cmp.Compare(a.id, b.id))
				}
				return cmp.Or(cmp.Compare(b.modified, a.modified), cmp.Compare(b.id, a.id))
			})
			filter := LibraryFilter{Sort: order}
			for pageIndex, size := range []int{50, 50, 9} {
				page, err := s.LibraryList(ctx, "one", filter)
				if err != nil {
					t.Fatal(err)
				}
				if len(page.Entries) != size || (page.NextCursor != "") != (pageIndex < 2) {
					t.Fatalf("page %d has %d entries and cursor %q", pageIndex+1, len(page.Entries), page.NextCursor)
				}
				for i, item := range page.Entries {
					if want := entries[pageIndex*50+i]; item.ID != want.publicID {
						t.Fatalf("page %d entry %d = %s, want file %d (ID %d)", pageIndex+1, i, item.Name, want.number, want.id)
					}
				}
				filter.Cursor = page.NextCursor
				if pageIndex != 0 {
					continue
				}
				if _, err := s.LibraryList(ctx, "two", filter); !errors.Is(err, fs.ErrInvalid) {
					t.Fatalf("cursor reuse across accounts: %v", err)
				}
				if _, err := s.LibraryList(ctx, "one", LibraryFilter{Owner: "mine", Sort: order, Cursor: filter.Cursor}); !errors.Is(err, fs.ErrInvalid) {
					t.Fatalf("cursor reuse across filters: %v", err)
				}
			}
		})
	}
}

func TestLibraryNaturalSortUsesDisplayName(t *testing.T) {
	s, _ := testLibrary(t, 0)
	ctx := t.Context()
	prefix := strings.Repeat("资料", 95)
	if err := s.Write(ctx, "one", "/"+prefix+"10.txt", []byte("sample"), 0644, false, false); err != nil {
		t.Fatal(err)
	}
	memory, err := s.CreateLibraryMemory(ctx, "one", "root", LibraryMemoryFields{Title: prefix + "2"})
	if err != nil {
		t.Fatal(err)
	}
	first, err := s.LibraryListPage(ctx, "one", LibraryFilter{Sort: "natural"}, 1)
	if err != nil || len(first.Entries) != 1 || first.Entries[0].ID != memory.Entry.ID || first.NextCursor == "" {
		t.Fatalf("first page: %+v, %v", first, err)
	}
	next, err := s.LibraryListPage(ctx, "one", LibraryFilter{Sort: "natural", Cursor: first.NextCursor}, 1)
	if err != nil || len(next.Entries) != 1 || next.Entries[0].Name != prefix+"10.txt" || next.NextCursor != "" {
		t.Fatalf("next page: %+v, %v", next, err)
	}
	if _, err := s.SaveLibraryMemory(ctx, "one", memory.Entry.ID, memory.Revision, LibraryMemoryFields{Title: prefix + "20"}); err != nil {
		t.Fatal(err)
	}
	page, err := s.LibraryList(ctx, "one", LibraryFilter{Sort: "natural"})
	if err != nil || len(page.Entries) != 2 || page.Entries[1].ID != memory.Entry.ID {
		t.Fatalf("after changing memory title: %+v, %v", page, err)
	}
	if err := s.Rename(ctx, "one", "/"+prefix+"10.txt", "/"+prefix+"30.txt"); err != nil {
		t.Fatal(err)
	}
	page, err = s.LibraryList(ctx, "one", LibraryFilter{Sort: "natural"})
	if err != nil || len(page.Entries) != 2 || page.Entries[0].ID != memory.Entry.ID {
		t.Fatalf("after renaming file: %+v, %v", page, err)
	}
}

func TestLibraryTreeFiltersAndHiddenUpload(t *testing.T) {
	s, _ := testLibrary(t, 0)
	ctx := t.Context()
	folder, err := s.CreateLibraryNode(ctx, "one", "folder", "Projects", "root")
	if err != nil {
		t.Fatal(err)
	}
	resource, err := s.CreateLibraryNode(ctx, "one", "skill", "Writing", folder.ID)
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
	if !slices.Contains(got, resource.ID) || !slices.Contains(got, note.ID) {
		t.Fatal(got)
	}
	if got := list("one", LibraryFilter{Query: "meeting"}); len(got) != 0 {
		t.Fatalf("body matched: %v", got)
	}
	if got := list("one", LibraryFilter{Query: "notes"}); !slices.Equal(got, []string{note.ID}) {
		t.Fatal(got)
	}
	if got := list("one", LibraryFilter{Kind: "skill"}); !slices.Equal(got, []string{resource.ID}) {
		t.Fatal(got)
	}
	if err := s.SetLibraryFavorite(ctx, "one", note.ID, true); err != nil {
		t.Fatal(err)
	}
	if got := list("one", LibraryFilter{View: "favorites"}); !slices.Equal(got, []string{note.ID}) {
		t.Fatal(got)
	}
	if got := list("one", LibraryFilter{Sort: "natural"}); !slices.Equal(got, []string{folder.ID}) {
		t.Fatal(got)
	}
	draft, _, err := s.CreateChatUpload(ctx, "one", "fixture", "photo.txt", strings.NewReader("private draft"))
	if err != nil {
		t.Fatal(err)
	}
	if got := list("one", LibraryFilter{Query: "photo.txt"}); len(got) != 0 {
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
	resource, err := s.CreateLibraryNode(ctx, "one", "folder", "Writing", "root")
	if err != nil {
		t.Fatal(err)
	}
	entry, err := s.CreateSkill(ctx, "one", resource.ID, "working", []byte("+++\nname='Writer'\ndescription='Draft'\nlicense='MIT'\n+++\nInitial"))
	if err != nil {
		t.Fatal(err)
	}
	if err = s.Write(ctx, "one", "/Writing/working/snippets/demo", []byte("x"), 0644, true, false); err != nil {
		t.Fatal(err)
	}
	read, err := s.GetLibrarySkill(ctx, "one", entry.ID)
	if err != nil || read.Name != "working" || read.Description != "Draft" || read.Body != "Initial" {
		t.Fatalf("%+v %v", read, err)
	}
	member := func(p string) int64 {
		t.Helper()
		id, err := db.File.Query().Where(filePath("/Writing/working/"+p), file.NamespaceEQ(string(Space))).OnlyID(ctx)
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
	raw, err := s.Read(ctx, "one", "/Writing/working/SKILL.md")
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
	acceptTestShareLink(t, ctx, s, createTestShareLink(t, ctx, s, resource.ID, ShareViewer))
	shared, err := s.LibraryEntry(ctx, "two", entry.ID)
	if err != nil || shared.ShareID != resource.ID || shared.Role != ShareViewer {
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

func TestLibraryRecycleFolderWithSkillAndMemory(t *testing.T) {
	s, _ := testLibrary(t, 0)
	ctx := t.Context()
	folder, err := s.CreateLibraryNode(ctx, "one", "folder", "box", "root")
	if err != nil {
		t.Fatal(err)
	}
	resource, err := s.CreateLibraryNode(ctx, "one", "folder", "section", folder.ID)
	if err != nil {
		t.Fatal(err)
	}
	skill, err := s.CreateLibrarySkill(ctx, "one", resource.ID, "helper")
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
	for _, id := range []string{folder.ID, mem.ID, resource.ID, skill.ID} {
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
	for _, id := range []string{mem.ID, resource.ID} {
		current, err := s.LibraryEntry(ctx, "one", id)
		if err != nil || current.ParentID != folder.ID {
			t.Fatalf("%+v %v", current, err)
		}
	}
	if _, err = s.GetLibrarySkill(ctx, "one", skill.ID); err != nil {
		t.Fatal(err)
	}
	if err = s.RemoveLibraryNode(ctx, "one", skill.ID); err != nil {
		t.Fatal(err)
	}
	entries, err = s.ListTrash(ctx, "one", "", 10)
	if err != nil || len(entries) != 1 || entries[0].LibraryKind() != "skill" {
		t.Fatal(entries, err)
	}
	if err = s.RestoreTrash(ctx, "one", entries[0].ID); err != nil {
		t.Fatal(err)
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
	if _, err := s.CreateLibraryNode(ctx, "one", "skill", "Tools", dir.ID); err != nil {
		t.Fatal(err)
	}
	if err := s.LibraryActions(ctx, "one", &dir); err != nil || !dir.CanCopy || !dir.CanMove {
		t.Fatalf("mixed folder: %+v, %v", dir, err)
	}
	if _, err := s.CopyLibraryNode(ctx, "one", dir.ID, "root", "partial"); err != nil {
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

func TestWorkflowSkillDraft(t *testing.T) {
	s, _ := testLibrary(t, 0)
	ctx := t.Context()
	save := func(body string) (LibraryEntry, error) {
		return s.CreateWorkflowSkill(ctx, "one", "root", "draft", "weekly-review", "Review changes", body)
	}
	if _, err := save(""); !errors.Is(err, fs.ErrInvalid) {
		t.Fatalf("empty: %v", err)
	}
	long := strings.Repeat("x", documentFrontmatterLimit)
	if _, err := s.CreateWorkflowSkill(ctx, "one", "root", "draft", "weekly-review", long, "Run tests"); !errors.Is(err, fs.ErrInvalid) {
		t.Fatalf("unreadable manifest was saved as a plain folder: %v", err)
	}
	created, err := save("Compare branches\nRun tests")
	if err != nil {
		t.Fatal(err)
	}
	retry, err := save("Compare branches\nRun tests")
	if err != nil || retry.ID != created.ID {
		t.Fatalf("retry: %v %v", retry, err)
	}
	if _, err := save("Changed"); !errors.Is(err, ErrVersionConflict) {
		t.Fatalf("conflict: %v", err)
	}
	skill, err := s.GetLibrarySkill(ctx, "one", created.ID)
	if err != nil || skill.Body != "Compare branches\nRun tests" || skill.Description != "Review changes" {
		t.Fatalf("skill: %+v %v", skill, err)
	}
	if _, err := s.CreateWorkflowSkill(ctx, "one", "root", "large", "large", "Review changes", long); err != nil {
		t.Fatalf("long body with a valid header: %v", err)
	}
}
