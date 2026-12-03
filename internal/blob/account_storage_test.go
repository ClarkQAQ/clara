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

	"clara/internal/db/ent"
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
	if _, err := store.InviteMember(ctx, "one", entry.ID, "two@example.test", ShareViewer); err != nil {
		t.Fatal(err)
	}
	roots := []SearchRoot{{Account: "one", Scope: Space, Path: root, Virtual: "/mnt/shared/" + entry.ID}}
	search := func(cursor string) SearchPage {
		t.Helper()
		result, err := store.SearchNodes(ctx, "two", roots, "\u91ca\u538b\u66f2\u7ebf", cursor, 1)
		if err != nil {
			t.Fatal(err)
		}
		return result
	}
	if got := search(""); len(got.Hits) != 0 {
		t.Fatalf("pending grant exposed %+v", got)
	}
	if err := store.RespondToInvite(ctx, "two", entry.ID, true); err != nil {
		t.Fatal(err)
	}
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

func TestPinnedSkillSurvivesPublisherUpdateUntilRevoked(t *testing.T) {
	store, _ := testLibrary(t, 0)
	ctx := t.Context()
	skills := store.Scope(Skills)
	const root = "/sample"
	install := func(script, expected string) string {
		t.Helper()
		version, err := skills.ReplaceTree(ctx, "one", root, []TreeFile{
			{Path: "/SKILL.md", Mode: 0600, Body: []byte("---\nname: sample\ndescription: Sample\n---\nUse helper.txt.\n")},
			{Path: "/helper.txt", Mode: 0600, Body: []byte(script)},
		}, expected)
		if err != nil {
			t.Fatal(err)
		}
		return version
	}
	first := install("old helper", "")
	entry, err := skills.Stat(ctx, "one", root)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.InviteMember(ctx, "one", entry.ID, "two@example.test", ShareViewer); err != nil {
		t.Fatal(err)
	}
	if err := store.RespondToInvite(ctx, "two", entry.ID, true); err != nil {
		t.Fatal(err)
	}
	if err := store.EnableSharedSkill(ctx, "two", entry.ID, first); err != nil {
		t.Fatal(err)
	}
	second := install("new helper", first)
	body, _, err := store.SharedSkillReadVersion(ctx, "two", entry.ID, "/helper.txt")
	if err != nil || string(body) != "old helper" {
		t.Fatalf("pinned script after update = %q, %v", body, err)
	}
	pinned, err := store.SharedSkillDownloadMetadata(ctx, "two", entry.ID, "/helper.txt")
	if err != nil {
		t.Fatal(err)
	}
	if body, err := store.ReadDownload(ctx, pinned); err != nil || string(body) != "old helper" {
		t.Fatalf("pinned download after update = %q, %v", body, err)
	}
	if err := store.EnableSharedSkill(ctx, "two", entry.ID, second); err != nil {
		t.Fatal(err)
	}
	body, _, err = store.SharedSkillReadVersion(ctx, "two", entry.ID, "/helper.txt")
	if err != nil || string(body) != "new helper" {
		t.Fatalf("upgraded script = %q, %v", body, err)
	}
	if err := store.RemoveMember(ctx, "one", entry.ID, "two"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := store.SharedSkillReadVersion(ctx, "two", entry.ID, "/helper.txt"); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("revoked skill = %v", err)
	}
	if _, err := store.SharedSkillDownloadMetadata(ctx, "two", entry.ID, "/helper.txt"); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("revoked skill download = %v", err)
	}
}

func TestStorageWatchReplaysCommittedChangesAndRechecksGrant(t *testing.T) {
	store, _ := testLibrary(t, 0)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	if err := store.Mkdir(ctx, "one", "/shared", 0755, false); err != nil {
		t.Fatal(err)
	}
	node, err := store.Stat(ctx, "one", "/shared")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.InviteMember(ctx, "one", node.ID, "two@example.test", ShareEditor); err != nil {
		t.Fatal(err)
	}
	if err := store.RespondToInvite(ctx, "two", node.ID, true); err != nil {
		t.Fatal(err)
	}
	if err := store.SharedWrite(ctx, "two", node.ID, "/first.txt", []byte("test"), 0600, false, false, ""); err != nil {
		t.Fatal(err)
	}
	id, _ := storageID(node.ID)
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
	if err := store.RemoveMember(ctx, "one", node.ID, "two"); err != nil {
		t.Fatal(err)
	}
	if _, err := store.readNodeChanges(ctx, "two", id, changes.Sequence, false); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("watch after revoke = %v", err)
	}
}

func TestSharedAgentsFolderExcludesPrivateWorkspacePaths(t *testing.T) {
	store, _ := testLibrary(t, 0)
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
	if _, err := store.InviteMember(ctx, "one", node.ID, "two@example.test", ShareEditor); err != nil {
		t.Fatal(err)
	}
	if err := store.RespondToInvite(ctx, "two", node.ID, true); err != nil {
		t.Fatal(err)
	}
	entries, err := store.SharedList(ctx, "two", node.ID, "/")
	if err != nil || len(entries) != 2 || entries[0].Path != "/notes.txt" || entries[1].Path != "/projects-notes.txt" {
		t.Fatalf("shared list = %+v, %v", entries, err)
	}
	for _, name := range paths[2:] {
		if _, _, err := store.SharedReadVersion(ctx, "two", node.ID, name); !errors.Is(err, fs.ErrNotExist) {
			t.Fatalf("shared read of %s = %v", name, err)
		}
		if err := store.SharedWrite(ctx, "two", node.ID, name, []byte("change"), 0600, false, true, ""); !errors.Is(err, fs.ErrNotExist) {
			t.Fatalf("shared write of %s = %v", name, err)
		}
	}
	if err := store.SharedRename(ctx, "two", node.ID, "/notes.txt", "/projects/team/copied.txt", false); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("shared move into private directory = %v", err)
	}
	if err := store.SharedRemove(ctx, "two", node.ID, "/", true); !errors.Is(err, fs.ErrPermission) {
		t.Fatalf("recursive removal of shared root = %v", err)
	}
	roots := []SearchRoot{{Account: "one", Scope: Space, Path: root, Virtual: "/mnt/shared/" + node.ID}}
	next := ""
	for _, name := range paths[:2] {
		result, err := store.SearchNodes(ctx, "two", roots, "fixture", next, 1)
		if err != nil || len(result.Hits) != 1 || result.Hits[0].Path != roots[0].Virtual+name {
			t.Fatalf("search page for %s = %+v, %v", name, result, err)
		}
		next = result.NextCursor
	}
	if next != "" {
		t.Fatalf("search cursor includes inaccessible results: %s", next)
	}
	id, err := storageID(node.ID)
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
	if err := store.Write(ctx, "one", root+"/outputs/new.txt", []byte("private"), 0600, false, false); err != nil {
		t.Fatal(err)
	}
	changes, err := store.readNodeChanges(ctx, "two", id, head.Sequence, false)
	if err != nil || len(changes.Changes) > 0 || changes.Sequence != head.Sequence {
		t.Fatalf("watch exposed private write = %+v, %v", changes, err)
	}
	if err := store.Rename(ctx, "one", root+"/watch.txt", root+"/outputs/moved.txt"); err != nil {
		t.Fatal(err)
	}
	changes, err = store.readNodeChanges(ctx, "two", id, head.Sequence, false)
	if err != nil || len(changes.Changes) != 1 || changes.Changes[0].Path != "" ||
		changes.Changes[0].PreviousPath != "/watch.txt" || changes.Changes[0].Revision != "" {
		t.Fatalf("watch move into private path = %+v, %v", changes, err)
	}
	if err := store.Rename(ctx, "one", root+"/outputs/moved.txt", root+"/returned.txt"); err != nil {
		t.Fatal(err)
	}
	changes, err = store.readNodeChanges(ctx, "two", id, changes.Sequence, false)
	if err != nil || len(changes.Changes) != 1 || changes.Changes[0].Path != "/returned.txt" ||
		changes.Changes[0].PreviousPath != "" || changes.Changes[0].Revision == "" {
		t.Fatalf("watch move out of private path = %+v, %v", changes, err)
	}
}

func TestAccountStorageSearchScale(t *testing.T) {
	if os.Getenv("CLARA_WIKI_SCALE_TEST") != "1" {
		t.Skip("set CLARA_WIKI_SCALE_TEST=1 to run the 10,000-node acceptance test")
	}
	store, db := testLibrary(t, 0)
	ctx := t.Context()
	kinds := []Scope{Space, Index, Skills}
	for start := 0; start < 10_020; start += 100 {
		if err := db.Write(ctx, func(tx *ent.Tx) error {
			var nodes []*ent.FileCreate
			for i := start; i < min(start+100, 10_020); i++ {
				owner, body := "one", "\u4e0a\u7ebf\u6b65\u9aa4 \u53d1\u5e03\u624b\u518c Deployment procedure."
				if i >= 10_000 {
					owner, body = "two", "\u4e0a\u7ebf\u6b65\u9aa4 \u53d1\u5e03\u624b\u518c Deployment \u9ed1\u66dc\u77f3 private."
				}
				kind := kinds[i%len(kinds)]
				nodes = append(nodes, tx.File.Create().SetAccountID(owner).SetKind(string(kind)).SetMode(0600).
					SetPath([]byte(fmt.Sprintf("/handbook_%05d.md", i))).SetModifiedAt(1).SetSearchText(body).SetSearchIndexed(true))
			}
			rows, err := tx.File.CreateBulk(nodes...).Save(ctx)
			if err != nil {
				return err
			}
			for _, row := range rows {
				if err := store.Scope(Scope(row.Kind)).updateNodeIndex(ctx, tx, row); err != nil {
					return err
				}
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	}
	roots := []SearchRoot{{Account: "one", Scope: Space, Path: "/", Virtual: "/mnt/space"},
		{Account: "one", Scope: Index, Path: "/", Virtual: "/mnt/index"}, {Account: "one", Scope: Skills, Path: "/", Virtual: "/mnt/skills"}}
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
