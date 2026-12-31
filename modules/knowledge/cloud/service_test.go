package knowledge

import (
	"encoding/json"
	"errors"
	"io/fs"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"clara/internal/config"
	"clara/internal/selected/sharing/cloud"
	"clara/internal/selected/storage/cloud"
	store "clara/internal/store/cloud"
	"clara/internal/testutil"
	"clara/internal/testutil/billingfixture"
	"clara/internal/testutil/postgresfixture"
	"clara/internal/testutil/sharefixture"
)

func editorFixture(t *testing.T, databaseURL string, quota int64) *Service {
	t.Helper()
	root := t.TempDir()
	database, err := store.Initialize(t.Context(), store.Config{DataRoot: root, DatabaseURL: databaseURL})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = database.Close() })
	for _, name := range []string{"owner", "editor", "viewer", "other"} {
		if err := testutil.Account(t.Context(), database, name, name+"@example.test"); err != nil {
			t.Fatal(err)
		}
	}
	billingfixture.Enable(t, database, quota)
	storage, err := blob.New(t.Context(), database, config.Env{DataRoot: root, BlobBackend: "localfs",
		MaxFileBytes: 1 << 20, TrashRetention: time.Hour})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(storage.Close)
	return New(database, storage)
}

func TestFileEditors(t *testing.T) {
	t.Run("SQLite", func(t *testing.T) { testFileEditors(t, "") })
	t.Run("PostgreSQL", func(t *testing.T) { testFileEditors(t, postgresfixture.DSN(t)) })
}

func testFileEditors(t *testing.T, dsn string) {
	s := editorFixture(t, dsn, 0)
	ctx := t.Context()
	folder, err := s.Blobs.CreateLibraryNode(ctx, "owner", "folder", "Team", "root")
	if err != nil {
		t.Fatal(err)
	}
	for _, actor := range []string{"editor", "viewer"} {
		sharefixture.Join(t, ctx, s.Blobs, "owner", actor, sharing.ShareTarget{EntryID: folder.ID}, actor)
	}
	for _, kind := range []string{"page", "memory", "skill"} {
		t.Run(kind, func(t *testing.T) {
			extra := `{"custom":{"enabled":true}}`
			create := CreatePageInput{ParentID: folder.ID, Kind: kind, Title: kind, Description: "Guide", Tags: []string{"plan"}, Markdown: "Original", FrontmatterJSON: &extra}
			if _, err := s.CreatePage(ctx, "viewer", create); !errors.Is(err, fs.ErrPermission) {
				t.Fatalf("viewer created %s: %v", kind, err)
			}
			p, err := s.CreatePage(ctx, "editor", create)
			if err != nil {
				t.Fatal(err)
			}
			if p.Kind != kind || p.Role != RoleEditor || !p.CanRename || p.SessionID == "" || p.FrontmatterJSON != extra || p.ParentID != folder.ID {
				t.Fatalf("initial editor: %+v", p)
			}
			entry, err := s.Blobs.LibraryEntry(ctx, "viewer", p.ID)
			if err != nil || entry.OwnerID != "owner" || entry.OwnerName != "owner" || entry.CreatorID != "editor" || entry.CreatorName != "editor" {
				t.Fatalf("shared document creator: %+v, %v", entry, err)
			}
			name := "/Team/" + kind + ".md"
			if kind == "skill" {
				name = "/Team/" + kind
			}
			node, err := s.Blobs.Stat(ctx, "owner", name)
			if err != nil || node.ID != p.ID {
				t.Fatalf("file identity: %+v %v", node, err)
			}
			if _, err = s.GetPage(ctx, "other", p.ID); !errors.Is(err, fs.ErrNotExist) {
				t.Fatalf("outsider read: %v", err)
			}
			if _, err = s.CreatePage(ctx, "owner", create); !errors.Is(err, fs.ErrExist) {
				t.Fatalf("create collision: %v", err)
			}
			input := UpdatePageInput{Title: "Revised " + kind, Description: "Terms", Tags: []string{"v1"}, BaseRevision: p.Revision, BaseMetadataRevision: &p.MetadataRevision, SessionID: p.SessionID}
			if _, err = s.UpdatePage(ctx, "viewer", p.ID, input); !errors.Is(err, fs.ErrPermission) {
				t.Fatalf("viewer write: %v", err)
			}
			updated, err := s.UpdatePage(ctx, "editor", p.ID, input)
			if err != nil {
				t.Fatal(err)
			}
			if updated.ID != p.ID || updated.SessionID != p.SessionID || updated.MetadataRevision != 1 || updated.Revision != 0 || updated.FrontmatterJSON != extra {
				t.Fatalf("metadata edit: %+v", updated)
			}
			if _, err = s.UpdatePage(ctx, "editor", p.ID, input); !errors.Is(err, ErrConflict) {
				t.Fatalf("stale metadata: %v", err)
			}
			ch, err := s.Changes(ctx, "viewer", p.ID, p.SessionID, 0, 0)
			if err != nil || !ch.Reset || ch.Page.Title != input.Title || ch.Page.Role != RoleViewer || ch.Page.CanRename {
				t.Fatalf("metadata snapshot: %+v, %v", ch, err)
			}
			newName := strings.Replace(name, "/Team/", "/Team/Revised ", 1)
			raw, err := s.Blobs.Read(ctx, "owner", documentPath(kind, newName))
			if err != nil || !strings.HasSuffix(string(raw), "\nOriginal") {
				t.Fatalf("renamed file: %q, %v", raw, err)
			}
			markdown := "Changed\n"
			edit := ApplyInput{SessionID: p.SessionID, ClientID: "one", OperationID: "source", Markdown: &markdown}
			if _, err = s.Apply(ctx, "viewer", p.ID, edit); !errors.Is(err, fs.ErrPermission) {
				t.Fatalf("viewer edit: %v", err)
			}
			result, err := s.Apply(ctx, "editor", p.ID, edit)
			if err != nil || result.Page.Markdown != markdown || result.Page.Revision != 1 || result.Page.MetadataRevision != 1 || !slices.Equal(result.Page.Tags, input.Tags) {
				t.Fatalf("apply: %+v, %v", result, err)
			}
			retry, err := s.Apply(ctx, "editor", p.ID, edit)
			if err != nil || retry.Batch.ToRevision != 1 {
				t.Fatalf("retry: %+v, %v", retry, err)
			}
			changes, err := s.Changes(ctx, "viewer", p.ID, p.SessionID, 0, 1)
			if err != nil || changes.Reset || len(changes.Batches) != 1 || changes.Batches[0].ToRevision != 1 {
				t.Fatalf("changes: %+v, %v", changes, err)
			}
			other := "another edit"
			edit.Markdown = &other
			if _, err = s.Apply(ctx, "editor", p.ID, edit); !errors.Is(err, ErrConflict) {
				t.Fatalf("reused operation: %v", err)
			}
			fresh := New(s.DB, s.Blobs)
			reloaded, err := fresh.GetPage(ctx, "owner", p.ID)
			if err != nil || reloaded.Markdown != markdown || reloaded.SessionID == p.SessionID || reloaded.Revision != 0 || reloaded.Title != input.Title || reloaded.FrontmatterJSON != extra {
				t.Fatalf("restarted editor: %+v, %v", reloaded, err)
			}
			if _, err = fresh.Apply(ctx, "owner", p.ID, edit); !errors.Is(err, ErrConflict) {
				t.Fatalf("lost session reused revision 0: %v", err)
			}
			if err := s.Blobs.MoveLibraryNodes(ctx, "owner", []string{p.ID}, "root"); err != nil {
				t.Fatal(err)
			}
			if _, err := s.Changes(ctx, "viewer", p.ID, p.SessionID, 1, 1); !errors.Is(err, fs.ErrNotExist) {
				t.Fatalf("moved file still visible: %v", err)
			}
			if err := s.Blobs.RemoveLibraryNode(ctx, "owner", p.ID); err != nil {
				t.Fatal(err)
			}
			if _, err = s.GetPage(ctx, "owner", p.ID); !errors.Is(err, fs.ErrNotExist) {
				t.Fatalf("deleted file visible: %v", err)
			}
		})
	}
}

func TestExternalWritesResetFileEditor(t *testing.T) {
	s := editorFixture(t, "", 0)
	ctx := t.Context()
	const header = "---\ntitle: Translate\nname: Translate\n# Keep header formatting\ncustom: [a, b]\n---\n"
	const target = "/Translate/SKILL.md"
	if err := s.Blobs.Write(ctx, "owner", target, []byte(header+"hello"), 0600, true, false); err != nil {
		t.Fatal(err)
	}
	dir, err := s.Blobs.Stat(ctx, "owner", "/Translate")
	if err != nil {
		t.Fatal(err)
	}
	p, err := s.GetPage(ctx, "owner", dir.ID)
	if err != nil || p.Kind != "skill" || p.Title != "Translate" {
		t.Fatalf("skill: %+v, %v", p, err)
	}
	manifest, err := s.Blobs.Stat(ctx, "owner", target)
	if err != nil {
		t.Fatal(err)
	}
	start := uint32(len(header))
	stop, err := s.BeginAgentEdit(ctx, "owner", manifest.ID, "Agent", start+1, start+4)
	if err != nil || stop == nil {
		t.Fatalf("agent activity: %v", err)
	}
	changes, err := s.Changes(ctx, "owner", dir.ID, p.SessionID, 0, 0)
	if err != nil || len(changes.Agents) != 1 || changes.Agents[0].Anchor != 1 || changes.Agents[0].Head != 4 {
		t.Fatalf("activity: %+v, %v", changes, err)
	}
	oldVersion, err := s.Blobs.Revision(ctx, "owner", target)
	if err != nil {
		t.Fatal(err)
	}
	step := json.RawMessage(`{"stepType":"replace","from":1,"to":1,"slice":{"content":[{"type":"text","text":"A"}]}}`)
	input := ApplyInput{SessionID: p.SessionID, ClientID: "owner", OperationID: "edit", Steps: []json.RawMessage{step}}
	applied, err := s.Apply(ctx, "owner", p.ID, input)
	if err != nil || applied.Page.Markdown != "Ahello" {
		t.Fatalf("rich edit: %+v, %v", applied, err)
	}
	if err = s.Blobs.WriteIfMatch(ctx, "owner", target, []byte(header+"agent"), 0600, false, oldVersion); !errors.Is(err, blob.ErrVersionConflict) {
		t.Fatalf("stale agent write: %v", err)
	}
	stop()
	raw, err := s.Blobs.Read(ctx, "owner", target)
	if err != nil || string(raw) != header+"Ahello" {
		t.Fatalf("body edit rewrote header: %q, %v", raw, err)
	}
	stop, err = s.BeginAgentEdit(ctx, "owner", manifest.ID, "Quick", start, start+6)
	if err != nil || stop == nil {
		t.Fatalf("second agent activity: %v", err)
	}
	if err = s.Blobs.Write(ctx, "owner", target, []byte(header+"external"), 0600, false, true); err != nil {
		t.Fatal(err)
	}
	stop()
	input.OperationID = "stale"
	input.BaseRevision = applied.Page.Revision
	if _, err = s.Apply(ctx, "owner", p.ID, input); !errors.Is(err, ErrConflict) {
		t.Fatalf("overwrote external edit: %v", err)
	}
	reset, err := s.Changes(ctx, "owner", p.ID, p.SessionID, 1, 0)
	if err != nil || !reset.Reset || reset.Page.SessionID == p.SessionID || reset.Page.Markdown != "external" || len(reset.Agents) != 0 {
		t.Fatalf("reset: %+v, %v", reset, err)
	}
	if last := reset.LastAgent; last.Name != "Quick" || last.SessionID != p.SessionID || last.Revision != 1 || last.Head != 6 {
		t.Fatalf("missed selection before reset: %+v", last)
	}
}

func TestConcurrentFileEditorWrites(t *testing.T) {
	s := editorFixture(t, "", 0)
	ctx := t.Context()
	p, err := s.CreatePage(ctx, "owner", CreatePageInput{Title: "Notes.md", Markdown: "Original"})
	if err != nil {
		t.Fatal(err)
	}
	if p.Title != "Notes" {
		t.Fatalf("title %q", p.Title)
	}
	var edits sync.WaitGroup
	results := make(chan error, 2)
	for _, value := range []string{"one", "two"} {
		edits.Go(func() {
			_, err := s.Apply(ctx, "owner", p.ID, ApplyInput{SessionID: p.SessionID, OperationID: value, ClientID: value, Markdown: &value})
			results <- err
		})
	}
	edits.Wait()
	a, b := <-results, <-results
	if !(a == nil && errors.Is(b, ErrConflict) || b == nil && errors.Is(a, ErrConflict)) {
		t.Fatalf("write race: %v %v", a, b)
	}
	if _, err := s.Blobs.Stat(ctx, "owner", "/Notes.md"); err != nil {
		t.Fatal(err)
	}
}
