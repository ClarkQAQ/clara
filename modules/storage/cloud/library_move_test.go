package blob

import (
	"errors"
	"io/fs"
	"testing"

	"clara/internal/selected/sharing/cloud"
	"clara/internal/testutil"
)

func TestMoveLibraryNodesPreservesTreeAndIDs(t *testing.T) {
	s, _ := testLibrary(t, 0)
	ctx := t.Context()
	for _, name := range []string{"/source/folder/nested/child.txt", "/incoming/note.txt", "/target/kept.txt"} {
		if err := s.Write(ctx, "one", name, []byte(name), 0644, true, false); err != nil {
			t.Fatal(err)
		}
	}
	locate := func(name string) LibraryEntry {
		t.Helper()
		item, err := s.LocateLibraryEntry(ctx, "one", LibraryLocator{Path: name})
		if err != nil {
			t.Fatal(err)
		}
		return item
	}
	folder := locate("/source/folder")
	nested := locate("/source/folder/nested")
	child := locate("/source/folder/nested/child.txt")
	note := locate("/incoming/note.txt")
	kept := locate("/target/kept.txt")
	target := locate("/target")
	ids := []string{child.ID, note.ID, folder.ID, kept.ID, folder.ID}
	for _, parentID := range []string{folder.ID, nested.ID} {
		if err := s.MoveLibraryNodes(ctx, "one", ids, parentID); !errors.Is(err, fs.ErrInvalid) {
			t.Fatalf("move into selected folder or its descendant: %v", err)
		}
	}
	for attempt := 0; attempt < 2; attempt++ {
		if err := s.MoveLibraryNodes(ctx, "one", ids, target.ID); err != nil {
			t.Fatalf("move attempt %d: %v", attempt+1, err)
		}
	}
	for _, want := range []struct{ id, name, parentID string }{
		{folder.ID, "/target/folder", target.ID},
		{nested.ID, "/target/folder/nested", folder.ID},
		{child.ID, "/target/folder/nested/child.txt", nested.ID},
		{note.ID, "/target/note.txt", target.ID},
		{kept.ID, "/target/kept.txt", target.ID},
	} {
		if got := locate(want.name); got.ID != want.id || got.ParentID != want.parentID {
			t.Errorf("%s: got ID %s and parent %s, want %s and %s", want.name, got.ID, got.ParentID, want.id, want.parentID)
		}
	}
	if err := s.MoveLibraryNodes(ctx, "one", []string{folder.ID}, "root"); err != nil {
		t.Fatal(err)
	}
	if got := locate("/folder"); got.ID != folder.ID || got.ParentID != "root" {
		t.Errorf("root destination: %+v", got)
	}
}

func TestMoveLibraryNodesRejectsConflictsAndUnownedItems(t *testing.T) {
	s, _ := testLibrary(t, 0)
	ctx := t.Context()
	for _, name := range []string{"/first/report.txt", "/second/report.txt", "/target/kept.txt"} {
		if err := s.Write(ctx, "one", name, []byte(name), 0644, true, false); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.Write(ctx, "two", "/shared/file.txt", []byte("shared"), 0644, true, false); err != nil {
		t.Fatal(err)
	}
	locate := func(actor, name string) LibraryEntry {
		t.Helper()
		item, err := s.LocateLibraryEntry(ctx, actor, LibraryLocator{Path: name})
		if err != nil {
			t.Fatal(err)
		}
		return item
	}
	first := locate("one", "/first/report.txt")
	second := locate("one", "/second/report.txt")
	target := locate("one", "/target")
	shared := locate("two", "/shared")
	sharedFile := locate("two", "/shared/file.txt")
	link, err := s.CreateShareLink(ctx, "two", sharing.ShareTarget{EntryID: shared.ID}, sharing.ShareLinkOptions{Role: ShareEditor}, testutil.ShareLinkBox(t))
	if err != nil {
		t.Fatal(err)
	}
	if result, err := s.AcceptShareLink(ctx, "one", link.Token, link.Role); err != nil || result.Status != sharing.ShareLinkAlreadyJoined {
		t.Fatalf("accept share link: %+v, %v", result, err)
	}
	skill, err := s.CreateLibraryNode(ctx, "one", "skill", "Tool", "root")
	if err != nil {
		t.Fatal(err)
	}
	kept := locate("one", "/target/kept.txt")
	for _, tc := range []struct {
		name string
		ids  []string
		to   string
		err  error
	}{
		{"same name from two sources", []string{first.ID, second.ID}, target.ID, fs.ErrExist},
		{"shared source", []string{first.ID, sharedFile.ID}, target.ID, fs.ErrPermission},
		{"shared destination", []string{first.ID}, shared.ID, fs.ErrPermission},
		{"file destination", []string{first.ID}, kept.ID, fs.ErrPermission},
		{"skill destination", []string{first.ID}, skill.ID, fs.ErrPermission},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := s.MoveLibraryNodes(ctx, "one", tc.ids, tc.to); !errors.Is(err, tc.err) {
				t.Fatalf("got %v, want %v", err, tc.err)
			}
			if _, err := s.Stat(ctx, "one", "/target/report.txt"); !errors.Is(err, fs.ErrNotExist) {
				t.Fatalf("move partially committed: %v", err)
			}
		})
	}
	for _, original := range []LibraryEntry{first, second, kept} {
		if got := locate("one", original.Path); got.ID != original.ID {
			t.Errorf("%s: current ID %s, original ID %s", original.Path, got.ID, original.ID)
		}
	}
}
