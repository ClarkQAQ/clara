package blob

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"slices"
	"testing"
	"time"

	ent "clara/ent/cloud"
)

func TestAccountNodeMetaSearchAndRestore(t *testing.T) {
	store, _ := testLibrary(t, 0)
	ctx := t.Context()
	const root = "/documents"
	for _, name := range []string{"first.md", "second.md"} {
		body := []byte("---\ntype: Note\ntitle: \u6062\u590d\u624b\u518c\n---\n\u6838\u9a8c\u91ca\u538b\u66f2\u7ebf\u3002\n")
		if err := store.Write(ctx, "one", path.Join(root, name), body, 0600, true, false); err != nil {
			t.Fatal(err)
		}
	}
	entry, err := store.PatchMeta(ctx, "one", root, map[string]any{"description": "\u8de8\u8d26\u53f7\u9650\u5b9a", "labels": map[string]any{"team": "infra"}}, 0)
	if err != nil || entry.ID == "" || entry.MetaRevision != 1 {
		t.Fatalf("meta update = %+v, %v", entry, err)
	}
	if _, err := store.PatchMeta(ctx, "one", root, map[string]any{"description": nil}, 0); !errors.Is(err, ErrVersionConflict) {
		t.Fatalf("stale meta write = %v", err)
	}
	link := createTestShareLink(t, ctx, store, entry.ID, ShareViewer)
	roots := []SearchRoot{{Account: "one", Scope: Space, Path: root, Virtual: "/shared/" + entry.ID}}
	search := func(cursor string) SearchPage {
		t.Helper()
		result, err := store.SearchNodes(ctx, "two", roots, "\u6062\u590d\u624b\u518c", cursor, 1)
		if err != nil {
			t.Fatal(err)
		}
		return result
	}
	if got := search(""); len(got.Hits) != 0 {
		t.Fatalf("pending grant exposed %+v", got)
	}
	acceptTestShareLink(t, ctx, store, link)
	first := search("")
	if len(first.Hits) != 1 || first.NextCursor == "" || first.Hits[0].Meta["title"] != "\u6062\u590d\u624b\u518c" {
		t.Fatalf("first search page = %+v", first)
	}
	if next := search(first.NextCursor); len(next.Hits) != 1 || first.Hits[0].Path == next.Hits[0].Path || next.NextCursor != "" {
		t.Fatalf("next search page = %+v", next)
	}
	if err := store.Remove(ctx, "one", root, true); err != nil {
		t.Fatal(err)
	}
	if _, err := store.SharedStat(ctx, "two", entry.ID, "/"); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("removed share visible = %v", err)
	}
	items, err := store.ListTrash(ctx, "one", "", 1)
	if err != nil || len(items) != 1 {
		t.Fatalf("trash = %+v, %v", items, err)
	}
	if err := store.RestoreTrash(ctx, "one", items[0].ID); err != nil {
		t.Fatal(err)
	}
	restored, err := store.SharedStat(ctx, "two", entry.ID, "/")
	if err != nil || restored.ID != entry.ID || restored.Meta["description"] != "\u8de8\u8d26\u53f7\u9650\u5b9a" || restored.MetaRevision != 1 {
		t.Fatalf("restored node = %+v, %v", restored, err)
	}
	if err := store.RemoveMember(ctx, "one", entry.ID, "two"); err != nil {
		t.Fatal(err)
	}
	if got := search(first.NextCursor); len(got.Hits) != 0 {
		t.Fatalf("revoked cursor exposed %+v", got)
	}
}

func TestStorageWatchReplaysCommittedChangesAndRechecksGrant(t *testing.T) {
	store, db := testLibrary(t, 0)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	if err := store.Mkdir(ctx, "one", "/shared", 0755, false); err != nil {
		t.Fatal(err)
	}
	node, err := store.Stat(ctx, "one", "/shared")
	if err != nil {
		t.Fatal(err)
	}
	link := createTestShareLink(t, ctx, store, node.ID, ShareEditor)
	acceptTestShareLink(t, ctx, store, link)
	if err := store.SharedWrite(ctx, "two", node.ID, "/first.txt", []byte("test"), 0600, false, false, ""); err != nil {
		t.Fatal(err)
	}
	id, err := ResolveFileID(ctx, db.Client, node.ID)
	if err != nil {
		t.Fatal(err)
	}
	head, err := store.readNodeChanges(ctx, "two", id, 0, true)
	if err != nil || !head.Reset || head.Sequence == 0 {
		t.Fatalf("start watch = %+v, %v", head, err)
	}
	if err := store.SharedRename(ctx, "two", node.ID, "/first.txt", "/renamed.txt", false); err != nil {
		t.Fatal(err)
	}
	changes, err := store.readNodeChanges(ctx, "two", id, head.Sequence, false)
	if err != nil || len(changes.Changes) != 1 || changes.Changes[0].Path != "/renamed.txt" || changes.Changes[0].PreviousPath != "/first.txt" {
		t.Fatalf("replayed changes = %+v, %v", changes, err)
	}
	fileID := changes.Changes[0].NodeID
	if !ValidFileID(fileID) {
		t.Fatalf("renamed file ID = %q", fileID)
	}
	if err := store.SharedRemove(ctx, "two", node.ID, "/renamed.txt", false); err != nil {
		t.Fatal(err)
	}
	changes, err = store.readNodeChanges(ctx, "two", id, changes.Sequence, false)
	if err != nil || len(changes.Changes) != 1 || changes.Changes[0].Operation != "remove" || changes.Changes[0].NodeID != fileID {
		t.Fatalf("removed file ID = %+v, %v", changes, err)
	}
	if err := store.RemoveMember(ctx, "one", node.ID, "two"); err != nil {
		t.Fatal(err)
	}
	if _, err := store.readNodeChanges(ctx, "two", id, changes.Sequence, false); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("watch after revoke = %v", err)
	}
}

func TestSharedAgentsFolderUsesRealPaths(t *testing.T) {
	store, db := testLibrary(t, 0)
	ctx := t.Context()
	const root = "/.agents"
	paths := []string{"/notes.txt", "/projects-notes.txt", "/projects/team/hidden.txt", "/outputs/chat/hidden.txt", "/MEMORY.md"}
	for _, name := range paths {
		if err := store.Write(ctx, "one", root+name, []byte("fixture text"), 0600, true, false); err != nil {
			t.Fatal(err)
		}
	}
	node, err := store.Stat(ctx, "one", root)
	if err != nil {
		t.Fatal(err)
	}
	link := createTestShareLink(t, ctx, store, node.ID, ShareEditor)
	acceptTestShareLink(t, ctx, store, link)
	entries, err := store.SharedList(ctx, "two", node.ID, "/")
	if err != nil || len(entries) != 5 {
		t.Fatalf("shared list = %+v, %v", entries, err)
	}
	for _, name := range paths[2:] {
		if data, _, err := store.SharedReadVersion(ctx, "two", node.ID, name); err != nil || string(data) != "fixture text" {
			t.Fatalf("shared read of %s = %v", name, err)
		}
		if err := store.SharedWrite(ctx, "two", node.ID, name, []byte("change"), 0600, false, true, ""); err != nil {
			t.Fatal(err)
		}
	}
	if err := store.SharedRemove(ctx, "two", node.ID, "/", true); !errors.Is(err, fs.ErrPermission) {
		t.Fatalf("recursive removal of shared root = %v", err)
	}
	roots := []SearchRoot{{Account: "one", Scope: Space, Path: root, Virtual: "/shared/" + node.ID}}
	next := ""
	for i := range 4 {
		result, err := store.SearchNodes(ctx, "two", roots, "txt", next, 1)
		if err != nil || len(result.Hits) != 1 || (result.NextCursor != "") != (i < 3) {
			t.Fatalf("search page %d = %+v, %v", i, result, err)
		}
		next = result.NextCursor
	}
	id, err := ResolveFileID(ctx, db.Client, node.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.SharedWrite(ctx, "two", node.ID, "/watch.txt", []byte("public"), 0600, false, false, ""); err != nil {
		t.Fatal(err)
	}
	head, err := store.readNodeChanges(ctx, "two", id, 0, true)
	if err != nil || !head.Reset || head.Sequence == 0 {
		t.Fatalf("initial shared watch = %+v, %v", head, err)
	}
	if err := store.SharedRename(ctx, "two", node.ID, "/watch.txt", "/outputs/moved.txt", false); err != nil {
		t.Fatal(err)
	}
	changes, err := store.readNodeChanges(ctx, "two", id, head.Sequence, false)
	if err != nil || len(changes.Changes) != 1 || changes.Changes[0].Path != "/outputs/moved.txt" ||
		changes.Changes[0].PreviousPath != "/watch.txt" || changes.Changes[0].Revision == "" {
		t.Fatalf("shared move = %+v, %v", changes, err)
	}
	if err := store.Rename(ctx, "one", root+"/outputs/moved.txt", "/outside.txt"); err != nil {
		t.Fatal(err)
	}
	changes, err = store.readNodeChanges(ctx, "two", id, changes.Sequence, false)
	if err != nil || len(changes.Changes) != 1 || changes.Changes[0].Path != "" ||
		changes.Changes[0].PreviousPath != "/outputs/moved.txt" || changes.Changes[0].Revision != "" {
		t.Fatalf("move outside shared folder = %+v, %v", changes, err)
	}
}

func TestAccountStorageSearchScale(t *testing.T) {
	if os.Getenv("CLARA_WIKI_SCALE_TEST") != "1" {
		t.Skip("set CLARA_WIKI_SCALE_TEST=1 to run the 10,000-node acceptance test")
	}
	store, db := testLibrary(t, 0)
	ctx := t.Context()

	for start := 0; start < 10_020; start += 100 {
		if err := db.Write(ctx, func(tx *ent.Tx) error {
			var nodes []*ent.FileCreate
			for i := start; i < min(start+100, 10_020); i++ {
				owner, description := "one", "\u4e0a\u7ebf\u6b65\u9aa4 \u53d1\u5e03\u624b\u518c Deployment procedure."
				if i >= 10_000 {
					owner, description = "two", "\u4e0a\u7ebf\u6b65\u9aa4 \u53d1\u5e03\u624b\u518c Deployment \u9ed1\u66dc\u77f3 private."
				}
				kind := Space
				name := fmt.Sprintf("/handbook_%05d.md", i)
				if kind == Space && i%4 == 0 {
					name = "/guides/reference" + name
				}
				nodes = append(nodes, tx.File.Create().SetAccountID(owner).SetNamespace(string(kind)).SetMode(0600).
					SetPath([]byte(name)).SetModifiedAt(1).SetMeta([]byte(fmt.Sprintf(`{"description":%q}`, description))))
			}
			rows, err := tx.File.CreateBulk(nodes...).Save(ctx)
			if err != nil {
				return err
			}
			for _, row := range rows {
				if err := store.Scope(Scope(row.Namespace)).updateNodeIndex(ctx, tx, row, true); err != nil {
					return err
				}
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	}
	roots := []SearchRoot{{Account: "one", Scope: Space, Path: "/", Virtual: "/mnt"}}
	private, err := store.SearchNodes(ctx, "one", roots, "\u9ed1\u66dc\u77f3", "", 20)
	if err != nil || len(private.Hits) > 0 {
		t.Fatalf("private result = %+v, %v", private, err)
	}
	var timings []time.Duration
	var cursor string
	for range 20 {
		started := time.Now()
		page, err := store.SearchNodes(ctx, "one", roots, "\u53d1\u5e03\u624b\u518c Deployment", cursor, 20)
		timings = append(timings, time.Since(started))
		if err != nil || len(page.Hits) != 20 || page.NextCursor == "" {
			t.Fatalf("scale search returned %d hits, cursor %q, error %v", len(page.Hits), page.NextCursor, err)
		}
		cursor = page.NextCursor
	}
	slices.Sort(timings)
	if p95 := timings[18]; p95 >= 500*time.Millisecond {
		t.Fatalf("10,000-node search P95 %v exceeds 500ms", p95)
	} else {
		t.Logf("10,000-node search P95 %v", p95)
	}
}

func TestPageShareChangesFollowNestedEntries(t *testing.T) {
	s, db := testLibrary(t, 0)
	ctx := t.Context()
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	check(s.Write(ctx, "one", "/folder/shared.txt", []byte("test"), 0600, true, false))
	node, err := s.Stat(ctx, "one", "/folder/shared.txt")
	check(err)
	owner := db.WatchPageChanges("one")
	defer owner.Close()
	guest := db.WatchPageChanges("two")
	defer guest.Close()
	link := createTestShareLink(t, ctx, s, node.ID, ShareViewer)
	if !slices.Contains(owner.Take(), "sharing") || len(guest.Take()) != 0 {
		t.Fatal("new link did not notify just the owner")
	}
	checkShare := func() {
		t.Helper()
		if !slices.Contains(owner.Take(), "sharing") || !slices.Contains(guest.Take(), "library") {
			t.Fatal("missing membership change")
		}
	}
	acceptTestShareLink(t, ctx, s, link)
	checkShare()
	_, err = s.UpdateMember(ctx, "one", node.ID, "two", ShareEditor)
	check(err)
	checkShare()
	cursor := int64(0)
	checkCursor := func() {
		t.Helper()
		stop := errors.New("done")
		err := s.WatchShareActivity(ctx, "two", cursor, nil, func(seq int64) error {
			if seq <= cursor {
				t.Fatalf("stale share cursor %d, previous %d", seq, cursor)
			}
			cursor = seq
			return stop
		})
		if !errors.Is(err, stop) {
			t.Fatal(err)
		}
	}
	checkCursor()
	check(s.Rename(ctx, "one", "/folder", "/moved"))
	checkCursor()
	check(s.Remove(ctx, "one", "/moved", true))
	checkCursor()
	trash, err := s.ListTrash(ctx, "one", "", 1)
	check(err)
	if len(trash) != 1 {
		t.Fatalf("trash: %v", trash)
	}
	check(s.RestoreTrash(ctx, "one", trash[0].ID))
	checkCursor()
	owner.Take()
	guest.Take()
	check(s.RemoveMember(ctx, "two", node.ID, "two"))
	checkShare()
	check(s.Scope(HomeGreetings).Write(ctx, "one", HomeGreetingsPath, []byte("hello"), 0600, true, true))
	if !slices.Contains(owner.Take(), "greetings") || len(guest.Take()) != 0 {
		t.Fatal("greeting notification leaked or missing")
	}
}
