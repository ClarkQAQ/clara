package server

import (
	"encoding/json"
	"net/http"
	"slices"
	"testing"

	"clara/internal/blob"
	"clara/internal/config"
	"clara/internal/db/entstore"
	"clara/internal/id"
	"clara/internal/knowledge"
	v1 "clara/internal/rpc/cloud/v1"
	"clara/internal/testutil/sharefixture"
	"connectrpc.com/connect"
)

func TestComposerReferencesWithoutObjectReads(t *testing.T) {
	forEachServerDatabase(t, checkComposerReferencesWithoutObjectReads)
}

func checkComposerReferencesWithoutObjectReads(t *testing.T, db *entstore.Store) {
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
	pack, err := store.CreatePack(ctx, "one", blob.SkillPacks, "Writing")
	check(err)
	skills := store.Scope(blob.SkillPacks)
	body := []byte("---\nname: Review\ntitle: Editing\ndescription: Review a draft\ntags: [quality]\n---\nPrivate manifest body")
	check(skills.Write(ctx, "one", "/Writing/draft/SKILL.md", body, 0600, true, false))
	check(skills.Write(ctx, "one", "/Writing/broken/readme", body, 0600, true, false))
	draft, err := skills.Stat(ctx, "one", "/Writing/draft")
	check(err)
	missing, err := skills.Stat(ctx, "one", "/Writing/broken")
	check(err)
	check(store.Write(ctx, "one", "/manual.pdf", []byte("file"), 0600, false, false))
	check(store.Write(ctx, "one", "/report.txt", []byte("privatecontent"), 0600, false, false))
	_, err = store.PatchMeta(ctx, "one", "/report.txt", map[string]any{"category": map[string]any{"department": "indexedphrase"}}, 0)
	check(err)
	check(store.Write(ctx, "one", "/notes.md", []byte("---\ntags: [indexedphrase]\n---\nprivatecontent"), 0600, false, false))
	space, err := wiki.CreateSpace(ctx, "one", "Manuals", "Team documentation")
	check(err)
	page, err := wiki.CreatePage(ctx, "one", space.ID, knowledge.CreatePageInput{
		Title: "Checklist", Description: "Release steps", Markdown: "Private page body",
	})
	check(err)
	spaceEntry, err := store.LocateLibraryEntry(ctx, "one", blob.LibraryLocator{SpaceID: space.ID})
	check(err)
	pageEntry, err := store.LocateLibraryEntry(ctx, "one", blob.LibraryLocator{SpaceID: space.ID, PageID: page.ID})
	check(err)
	packInvite := sharefixture.Create(t, ctx, store, "one", blob.ShareTarget{EntryID: pack.ID}, blob.ShareViewer)
	spaceInvite := sharefixture.Create(t, ctx, store, "one", blob.ShareTarget{SpaceID: space.ID}, blob.ShareViewer)

	cold := coldSearchStore(t, db)
	app := fixture.app
	app.Blobs, app.Knowledge = cold, knowledge.New(db, cold)
	if _, err := app.ResolveComposerReferences(ctx, connect.NewRequest(&v1.ResolveComposerReferencesRequest{})); connect.CodeOf(err) != connect.CodeUnauthenticated {
		t.Fatalf("unauthenticated resolution: %v", err)
	}
	resolve := func(actor string, ids []string, paths ...string) *v1.ResolveComposerReferencesResponse {
		t.Helper()
		result, err := app.ResolveComposerReferences(ctx, wikiRequest(fixture, actor, &v1.ResolveComposerReferencesRequest{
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
	owned := "/mnt/skill-packs/Writing/draft/SKILL.md"
	shared := "/mnt/shared/" + pack.ID + "/draft/SKILL.md"
	expectReferences := func(got *v1.ResolveComposerReferencesResponse, path string) {
		t.Helper()
		if len(got.Skills) != 1 || got.Skills[0].EntryId != draft.ID || got.Skills[0].Name != "Review" ||
			got.Skills[0].Path != path || got.Skills[0].PackName != "Writing" || got.Skills[0].Description != "Review a draft" {
			t.Fatalf("skill metadata: %v", got)
		}
		if len(got.Wiki) != 2 || got.Wiki[0].PageId == got.Wiki[1].PageId {
			t.Fatalf("Wiki reference count: %v", got.Wiki)
		}
		for _, item := range got.Wiki {
			if item.SpaceId != space.ID || item.SpaceName != space.Name ||
				(item.PageId == "" && (item.Title != space.Name || item.Description != space.Description)) ||
				(item.PageId != "" && (item.PageId != page.ID || item.Title != page.Title || item.Description != page.Description)) {
				t.Fatalf("Wiki metadata: %v", item)
			}
		}
	}
	expectReferences(resolve("one", ids, owned, owned), owned)
	if item := resolve("one", nil, owned); len(item.Skills) != 1 || item.Skills[0].EntryId != draft.ID {
		t.Fatalf("legacy owned skill: %v", item)
	}
	if unavailable := resolve("one", nil, shared, "/mnt/skill-packs/Writing/draft/skill.md", "/mnt/skill-packs/Writing/broken/SKILL.md"); len(unavailable.Skills) != 0 {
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
	check(app.streamSkillPage(ctx, "two", &v1.ListSkillsRequest{Query: "quality", Limit: 3}, func(frame *v1.ListSkillsResponse) error {
		found = append(found, frame.Skills...)
		return nil
	}))
	if len(found) != 1 || found[0].Path != shared {
		t.Fatalf("indexed skill search: %v", found)
	}
	found = nil
	check(app.streamSkills(ctx, "two", func(skills []*v1.Skill) error {
		found = append(found, skills...)
		return nil
	}))
	if len(found) != 1 || found[0].Path != shared || found[0].Name != "Review" {
		t.Fatalf("full skill list: %v", found)
	}
	response := fixture.request(t, "two", http.MethodGet, "/api/library/packs/"+pack.ID+"/items", nil, http.StatusOK)
	var catalog struct{ Skills []managedSkill }
	check(json.Unmarshal(response.Body.Bytes(), &catalog))
	if len(catalog.Skills) != 2 || catalog.Skills[0].Valid || catalog.Skills[0].ID != "broken" ||
		!catalog.Skills[1].Valid || catalog.Skills[1].Name != "Review" || catalog.Skills[1].Title != "Editing" ||
		catalog.Skills[1].Path != shared || catalog.Skills[1].EntryID != draft.ID || catalog.Skills[1].Size != int64(len(body)) ||
		!slices.Equal(catalog.Skills[1].Tags, []string{"quality"}) {
		t.Fatalf("managed skills: %+v", catalog)
	}
	hits, err := app.SearchPages(ctx, wikiRequest(fixture, "two", &v1.SearchKnowledgePagesRequest{Query: "Release steps", Limit: 3}))
	check(err)
	if len(hits.Msg.Hits) != 1 || hits.Msg.Hits[0].Page.Id != page.ID {
		t.Fatalf("indexed page search: %v", hits.Msg)
	}
	hits, err = app.SearchPages(ctx, wikiRequest(fixture, "two", &v1.SearchKnowledgePagesRequest{Query: "Private page body", Limit: 3}))
	check(err)
	if len(hits.Msg.Hits) != 0 {
		t.Fatalf("page body matched: %v", hits.Msg)
	}
	spaces, err := app.ListSpaces(ctx, wikiRequest(fixture, "two", &v1.ListKnowledgeSpacesRequest{Query: "Manuals", Limit: 3}))
	check(err)
	if len(spaces.Msg.Spaces) != 1 || spaces.Msg.Spaces[0].Id != space.ID {
		t.Fatalf("space search: %v", spaces.Msg)
	}
	entries, err := cold.LibraryListPage(ctx, "one", blob.LibraryFilter{AttachmentsOnly: true, Query: "manual"}, 3)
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
	check(wiki.RemoveMember(ctx, "one", space.ID, "two"))
	if revoked := resolve("two", ids, shared); len(revoked.Wiki)+len(revoked.Skills) != 0 {
		t.Fatalf("revoked references: %v", revoked)
	}
	check(wiki.DeletePage(ctx, "one", space.ID, page.ID))
	if got := resolve("one", ids); len(got.Wiki) != 1 || got.Wiki[0].PageId != "" {
		t.Fatalf("deleted page: %v", got.Wiki)
	}
	check(wiki.DeleteSpace(ctx, "one", space.ID))
	if got := resolve("one", ids); len(got.Wiki) != 0 {
		t.Fatalf("deleted space: %v", got.Wiki)
	}
}
