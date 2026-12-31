package server

import (
	"net/http"
	"slices"
	"testing"

	"clara/internal/config"
	v1 "clara/internal/rpc/cloud/v1"
	knowledge "clara/internal/selected/knowledge/cloud"
	modulerpc "clara/internal/selected/knowledge/cloud/rpc"
	sharing "clara/internal/selected/sharing/cloud"
	blob "clara/internal/selected/storage/cloud"
	store "clara/internal/store/cloud"
	"clara/internal/testutil/sharefixture"
	"clara/pkg/util/id"
	"connectrpc.com/connect"
)

func TestComposerReferencesWithoutObjectReads(t *testing.T) {
	forEachServerDatabase(t, checkComposerReferencesWithoutObjectReads)
}

func checkComposerReferencesWithoutObjectReads(t *testing.T, db *store.Store) {
	ctx := t.Context()
	fixture := testLibraryWithStore(t, config.Env{DataRoot: t.TempDir(), BlobBackend: "localfs", MaxFileBytes: 1 << 20}, db)
	store := fixture.app.Blobs
	wiki := knowledge.New(db, store)
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	pack, err := store.CreateLibraryNode(ctx, "one", "folder", "Writing", "root")
	check(err)
	skills := store.Scope(blob.Space)
	body := []byte("---\nname: draft\ntitle: draft\ndescription: Review a draft\ntags: [quality]\n---\nPrivate manifest body")
	_, err = store.CreateSkill(ctx, "one", pack.ID, "draft", body)
	check(err)
	check(skills.Write(ctx, "one", "/Writing/broken/readme", body, 0600, true, false))
	draft, err := skills.Stat(ctx, "one", "/Writing/draft")
	check(err)
	missing, err := skills.Stat(ctx, "one", "/Writing/broken")
	check(err)
	check(store.Write(ctx, "one", "/manual.pdf", []byte("file"), 0600, false, false))
	check(store.Write(ctx, "one", "/report.txt", []byte("privatecontent"), 0600, false, false))
	_, err = store.PatchMeta(ctx, "one", "/report.txt", map[string]any{"description": "indexedphrase"}, 0)
	check(err)
	check(store.Write(ctx, "one", "/notes.md", []byte("---\ntags: [indexedphrase]\n---\nprivatecontent"), 0600, false, false))
	space, err := store.CreateLibraryNode(ctx, "one", "folder", "Manuals", "root")
	check(err)
	page, err := wiki.CreatePage(ctx, "one", knowledge.CreatePageInput{ParentID: space.ID,
		Title: "Checklist", Description: "Release steps", Markdown: "Private page body",
	})
	check(err)
	spaceEntry, err := store.LibraryEntry(ctx, "one", space.ID)
	check(err)
	pageEntry, err := store.LibraryEntry(ctx, "one", page.ID)
	check(err)
	packInvite := sharefixture.Create(t, ctx, store, "one", sharing.ShareTarget{EntryID: pack.ID}, blob.ShareViewer)
	spaceInvite := sharefixture.Create(t, ctx, store, "one", sharing.ShareTarget{EntryID: space.ID}, blob.ShareViewer)

	cold, err := blob.New(ctx, db, config.Env{DataRoot: t.TempDir(), BlobBackend: "localfs", MaxFileBytes: 1 << 20})
	check(err)
	app := fixture.app
	app.Blobs, app.Knowledge = cold, knowledge.New(db, cold)
	if _, err := app.endpoints().ResolveComposerReferences(ctx, connect.NewRequest(&v1.ResolveComposerReferencesRequest{})); connect.CodeOf(err) != connect.CodeUnauthenticated {
		t.Fatalf("unauthenticated resolution: %v", err)
	}
	resolve := func(actor string, ids []string, paths ...string) *v1.ResolveComposerReferencesResponse {
		t.Helper()
		result, err := app.endpoints().ResolveComposerReferences(ctx, wikiRequest(fixture, actor, &v1.ResolveComposerReferencesRequest{
			EntryIds: ids, SkillPaths: paths,
		}))
		check(err)
		return result.Msg
	}
	ids := []string{draft.ID, spaceEntry.ID}
	for range 200 {
		ids = append(ids, id.New("libfile"))
	}
	ids = append(ids, pageEntry.ID, pageEntry.ID, missing.ID, pack.ID, "invalid")
	owned := "/mnt/Writing/draft/SKILL.md"
	shared := "/shared/" + pack.ID + "/draft/SKILL.md"
	expectReferences := func(got *v1.ResolveComposerReferencesResponse, path string) {
		t.Helper()
		if len(got.Skills) != 1 || got.Skills[0].EntryId != draft.ID || got.Skills[0].Name != "draft" ||
			got.Skills[0].Path != path || got.Skills[0].Description != "Review a draft" {
			t.Fatalf("skill metadata: %v", got)
		}
		if len(got.Wiki) != 1 {
			t.Fatalf("Wiki reference count: %v", got.Wiki)
		}
		for _, item := range got.Wiki {
			if item.PageId != page.ID || item.Title != page.Title || item.Description != page.Description {
				t.Fatalf("Wiki metadata: %v", item)
			}
		}
	}
	expectReferences(resolve("one", ids, owned, owned), owned)
	if item := resolve("one", nil, owned); len(item.Skills) != 1 || item.Skills[0].EntryId != draft.ID {
		t.Fatalf("legacy owned skill: %v", item)
	}
	if unavailable := resolve("one", nil, shared, "/mnt/Writing/draft/skill.md", "/mnt/Writing/broken/SKILL.md"); len(unavailable.Skills) != 0 {
		t.Fatalf("unavailable skill paths: %v", unavailable)
	}
	if denied := resolve("two", ids, shared, owned); len(denied.Wiki)+len(denied.Skills) != 0 {
		t.Fatalf("unaccepted shares: %v", denied)
	}
	sharefixture.Accept(t, ctx, store, "two", packInvite)
	sharefixture.Accept(t, ctx, store, "two", spaceInvite)
	expectReferences(resolve("two", ids, shared), shared)
	if item := resolve("two", nil, shared); len(item.Skills) != 1 || item.Skills[0].EntryId != draft.ID {
		t.Fatalf("legacy shared skill: %v", item)
	}
	var found []*v1.Skill
	check(app.endpoints().StreamSkillPage(ctx, "two", &v1.ListSkillsRequest{Query: "quality", Limit: 3}, func(frame *v1.ListSkillsResponse) error {
		found = append(found, frame.Skills...)
		return nil
	}))
	if len(found) != 1 || found[0].Path != shared {
		t.Fatalf("indexed skill search: %v", found)
	}
	found = nil
	check(app.endpoints().StreamSkills(ctx, "two", func(skills []*v1.Skill) error {
		found = append(found, skills...)
		return nil
	}))
	if len(found) != 1 || found[0].Path != shared || found[0].Name != "draft" {
		t.Fatalf("full skill list: %v", found)
	}
	fixture.request(t, "two", http.MethodGet, "/api/library/packs/"+pack.ID+"/items", nil, http.StatusNotFound)
	candidates, _, err := cold.SkillCandidates(ctx, "two", "quality", 0, 3)
	check(err)
	if len(candidates) != 1 || candidates[0].Title != "draft" || candidates[0].EntryID != draft.ID || candidates[0].Size != int64(len(body)) || !slices.Equal(candidates[0].Tags, []string{"quality"}) {
		t.Fatalf("shared skill metadata: %+v", candidates)
	}
	hits, err := modulerpc.New(app.endpoints().rpcHost()).SearchPages(ctx, wikiRequest(fixture, "two", &v1.SearchKnowledgePagesRequest{Query: "Release steps", Limit: 3}))
	check(err)
	if len(hits.Msg.Hits) != 1 || hits.Msg.Hits[0].Page.Id != page.ID {
		t.Fatalf("indexed page search: %v", hits.Msg)
	}
	hits, err = modulerpc.New(app.endpoints().rpcHost()).SearchPages(ctx, wikiRequest(fixture, "two", &v1.SearchKnowledgePagesRequest{Query: "Private page body", Limit: 3}))
	check(err)
	if len(hits.Msg.Hits) != 0 {
		t.Fatalf("page body matched: %v", hits.Msg)
	}
	entries, err := cold.LibraryListPage(ctx, "one", blob.LibraryFilter{AttachmentsOnly: true, Query: "manual.pdf"}, 3)
	check(err)
	if len(entries.Entries) != 1 || entries.Entries[0].Name != "manual.pdf" {
		t.Fatalf("attachment search: %v", entries.Entries)
	}
	for _, query := range []string{"privatecontent", "Private manifest body", "Private page body"} {
		list, err := cold.LibraryListPage(ctx, "one", blob.LibraryFilter{Query: query}, 3)
		check(err)
		if len(list.Entries) != 0 {
			t.Fatalf("library body match for %q: %v", query, list.Entries)
		}
	}
	filter := blob.LibraryFilter{AttachmentsOnly: true, Query: "indexedphrase"}
	var previous string
	for i := range 2 {
		files, err := cold.LibraryListPage(ctx, "one", filter, 1)
		check(err)
		if len(files.Entries) != 1 || files.Entries[0].ID == previous || (files.NextCursor != "") != (i == 0) {
			t.Fatalf("indexed attachment page %d: %+v", i, files)
		}
		previous, filter.Cursor = files.Entries[0].ID, files.NextCursor
	}
	check(store.RemoveMember(ctx, "one", pack.ID, "two"))
	check(store.RemoveMember(ctx, "one", space.ID, "two"))
	if revoked := resolve("two", ids, shared); len(revoked.Wiki)+len(revoked.Skills) != 0 {
		t.Fatalf("revoked references: %v", revoked)
	}
	check(store.RemoveLibraryNode(ctx, "one", page.ID))
	if got := resolve("one", ids); len(got.Wiki) != 0 {
		t.Fatalf("deleted space: %v", got.Wiki)
	}
}
