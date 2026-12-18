package server

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"clara/internal/blob"
	"clara/internal/config"
	"clara/internal/db/ent/file"
	"clara/internal/db/ent/storageterm"
	"clara/internal/db/ent/trashfile"
	"clara/internal/db/ent/wikisearchterm"
	"clara/internal/db/entstore"
	"clara/internal/knowledge"
)

func TestMetadataSearchMigration(t *testing.T) {
	forEachServerDatabase(t, checkMetadataSearchMigration)
}

func checkMetadataSearchMigration(t *testing.T, db *entstore.Store) {
	ctx := t.Context()
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	store := testLibraryWithStore(t, config.Env{DataRoot: t.TempDir(), BlobBackend: "localfs", MaxFileBytes: 1 << 20}, db).app.Blobs
	wiki := knowledge.New(db, store)
	space, err := wiki.CreateSpace(ctx, "one", "Manuals", "")
	check(err)
	page, err := wiki.CreatePage(ctx, "one", space.ID, knowledge.CreatePageInput{
		Title: "Checklist", Tags: []string{"rollout"}, Markdown: "onlybody rollout",
	})
	check(err)
	check(db.WikiSearchTerm.Create().SetPageID(page.ID).SetSpaceID(space.ID).SetWeight(1).SetTerm("onlybody").Exec(ctx))

	const raw = "+++\nname='Guide'\ntitle='Checklist'\ntags=['rollout']\ncustom='ignoredfield'\n+++\nonlybody rollout"
	check(store.Write(ctx, "one", "/guide.md", []byte(raw), 0600, false, false))
	check(store.Copy(ctx, "one", "/guide.md", "/archived.md"))
	check(store.Remove(ctx, "one", "/archived.md", false))
	check(db.TrashFile.Update().SetSearchText(raw).Exec(ctx))
	_, err = store.CreatePack(ctx, "one", blob.SkillPacks, "Writing")
	check(err)
	check(store.Scope(blob.SkillPacks).Write(ctx, "one", "/Writing/guide/SKILL.md", []byte(raw), 0600, true, false))
	// Older releases could leave the directory cache stale after a manifest move.
	check(db.File.Update().Where(file.LibraryKindEQ("skill")).SetSearchText("---\ntags: [staletag]\n---\nonlybody").Exec(ctx))
	check(db.File.Update().Where(file.KindIn(string(blob.Space), string(blob.SkillPacks)), file.SearchPathHasSuffix(".md")).SetSearchText(raw).Exec(ctx))
	_, _, err = store.CreateChatUpload(ctx, "one", "pending", "draft.txt", strings.NewReader("onlybody"))
	check(err)
	check(db.File.Update().Where(file.LibraryHiddenEQ(true)).SetSearchText("onlybody").Exec(ctx))
	skill, err := db.File.Query().Where(file.LibraryKindEQ("skill")).Only(ctx)
	check(err)
	_, err = db.StorageTerm.Delete().Where(storageterm.NodeIDEQ(skill.ID), storageterm.TermEQ("rollout")).Exec(ctx)
	check(err)
	for _, term := range []string{"onlybody", "rollout"} {
		check(db.StorageTerm.Create().SetNodeID(skill.ID).SetWeight(1).SetTerm(term).Exec(ctx))
	}

	cold := coldSearchStore(t, db)
	for range 2 {
		check(cold.BackfillLibraryCatalog(ctx))
		state, err := db.Installation.Query().Only(ctx)
		check(err)
		if !state.MetadataSearchMigrated {
			t.Fatal("migration incomplete")
		}
	}
	if ok, err := db.File.Query().Where(file.Or(file.SearchTextContains("onlybody"), file.SearchTextContains("ignoredfield"))).Exist(ctx); err != nil || ok {
		t.Fatalf("old file cache retained: %t, %v", ok, err)
	}
	if ok, err := db.TrashFile.Query().Where(trashfile.SearchTextContains("onlybody")).Exist(ctx); err != nil || ok {
		t.Fatalf("old trash cache retained: %t, %v", ok, err)
	}
	if ok, err := db.StorageTerm.Query().Where(storageterm.WeightEQ(1)).Exist(ctx); err != nil || ok {
		t.Fatalf("old body posting retained: %t, %v", ok, err)
	}
	if ok, err := db.WikiSearchTerm.Query().Where(wikisearchterm.WeightEQ(1)).Exist(ctx); err != nil || ok {
		t.Fatalf("old wiki posting retained: %t, %v", ok, err)
	}
	skills, err := cold.LibraryList(ctx, "one", blob.LibraryFilter{Category: "skills", Query: "rollout"})
	check(err)
	if len(skills.Entries) != 1 || skills.Entries[0].ID != skill.PublicID {
		t.Fatalf("skill directory metadata not restored: %+v", skills)
	}
	if hits, err := cold.LibraryList(ctx, "one", blob.LibraryFilter{Category: "skills", Query: "staletag"}); err != nil || len(hits.Entries) != 0 {
		t.Fatalf("stale skill tag matched: %+v, %v", hits, err)
	}
	pages, err := knowledge.New(db, cold).Search(ctx, "one", nil, "rollout", "", 10)
	check(err)
	if len(pages.Hits) != 1 || pages.Hits[0].Page.ID != page.ID {
		t.Fatalf("wiki results = %+v", pages.Hits)
	}
	trash, err := store.ListTrash(ctx, "one", "", 1)
	check(err)
	if len(trash) != 1 {
		t.Fatalf("unexpected trash: %+v", trash)
	}
	check(store.RestoreTrash(ctx, "one", trash[0].ID))
	if data, err := store.Read(ctx, "one", "/archived.md"); err != nil || string(data) != raw {
		t.Fatalf("restored original: %q, %v", data, err)
	}
	if entry, err := store.Stat(ctx, "one", "/archived.md"); err != nil || entry.Meta["title"] != "Checklist" {
		t.Fatalf("restored labels: %+v, %v", entry, err)
	}
	if hits, err := store.LibraryList(ctx, "one", blob.LibraryFilter{Query: "onlybody"}); err != nil || len(hits.Entries) != 0 {
		t.Fatalf("restored body matched: %+v, %v", hits, err)
	}
}

// Reopen the catalog with empty caches and count every request to object storage.
func coldSearchStore(t *testing.T, db *entstore.Store) *blob.Store {
	t.Helper()
	var calls atomic.Int32
	endpoint := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		http.NotFound(w, r)
	}))
	t.Cleanup(func() {
		endpoint.Close()
		if count := calls.Load(); count != 0 {
			t.Errorf("metadata search made %d object requests", count)
		}
	})
	cold, err := blob.New(t.Context(), db, config.Env{
		DataRoot: t.TempDir(), BlobBackend: "s3fs", S3Endpoint: endpoint.URL, S3Bucket: "fixture",
		S3Region: "us-east-1", S3AccessKeyID: "test", S3SecretAccessKey: "test",
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(cold.Close)
	return cold
}
