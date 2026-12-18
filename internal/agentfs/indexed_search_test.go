package agentfs

import (
	"bytes"
	"encoding/json"
	"fmt"
	"image"
	"image/png"
	"path"
	"slices"
	"testing"

	"clara/internal/blob"
	"clara/internal/testutil/sharefixture"
)

func TestIndexedSearchLibraryKinds(t *testing.T) {
	store, _ := workspaceStore(t)
	ctx := t.Context()
	owner := Files{Store: store, Account: "one"}
	reader := Files{Store: store, Account: "two"}
	for _, kind := range []blob.Scope{blob.SkillPacks, blob.StickerPacks} {
		if _, err := store.CreatePack(ctx, owner.Account, kind, "search fixture"); err != nil {
			t.Fatal(err)
		}
	}
	skill := SkillPacksRoot + "/search fixture/brief"
	sticker := StickerPacksRoot + "/search fixture/wave.png"
	var icon bytes.Buffer
	if err := png.Encode(&icon, image.NewRGBA(image.Rect(0, 0, 1, 1))); err != nil {
		t.Fatal(err)
	}
	for _, fixture := range []struct {
		name, content string
	}{
		{skill + "/SKILL.md", "---\nname: Briefing\ndescription: Editorial fixture\ntags: [planning]\n---\nPrepare a project brief."},
		{sticker, icon.String()},
	} {
		if err := owner.namespace().Write(ctx, fixture.name, []byte(fixture.content), 0600, true, false); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := owner.namespace().PatchMeta(ctx, sticker, map[string]any{
		"title": "Waving hand", "description": "Friendly reaction", "tags": []string{"wave", "你好"},
	}, 0); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		kind, mode, query, target, title, description string
		tags                                          []string
	}{
		{"skill", "directory", "Editorial", skill, "Briefing", "Editorial fixture", []string{"planning"}},
		{"skill_pack", "directory", "fixture", path.Dir(skill), "search fixture", "", nil},
		{"sticker", "file", "你好", sticker, "Waving hand", "Friendly reaction", []string{"wave", "你好"}},
		{"sticker_pack", "directory", "fixture", path.Dir(sticker), "search fixture", "", nil},
	} {
		t.Run(tc.kind, func(t *testing.T) {
			hits, next := searchToolPage(t, owner, searchInput{Kind: tc.kind, Query: tc.query})
			if len(hits) != 1 || next != "" {
				t.Fatalf("search returned %+v, %q", hits, next)
			}
			hit := hits[0]
			if hit.Path != (Target{Scheme: "local", Path: tc.target}).String() || hit.Kind != tc.mode || hit.EntryKind != tc.kind || hit.Title != tc.title || hit.Description != tc.description || !slices.Equal(hit.Tags, tc.tags) {
				t.Fatalf("unexpected hit: %+v", hit)
			}
		})
	}
	pack, err := owner.namespace().Stat(ctx, path.Dir(skill))
	if err != nil {
		t.Fatal(err)
	}
	input := searchInput{Path: SharedRoot, Kind: "skill", Query: "Editorial"}
	link := sharefixture.Create(t, ctx, store, owner.Account, blob.ShareTarget{EntryID: pack.ID}, blob.ShareViewer)
	if hits, _ := searchToolPage(t, reader, input); len(hits) != 0 {
		t.Fatalf("pending share returned %+v", hits)
	}
	sharefixture.Accept(t, ctx, store, reader.Account, link)
	if hits, _ := searchToolPage(t, reader, input); len(hits) != 1 || hits[0].Path != "local://"+path.Join(SharedRoot, pack.ID, "brief") {
		t.Fatalf("accepted shared skill returned %+v", hits)
	}
	if err := store.RemoveMember(ctx, owner.Account, pack.ID, reader.Account); err != nil {
		t.Fatal(err)
	}
	if hits, _ := searchToolPage(t, reader, input); len(hits) != 0 {
		t.Fatalf("revoked share returned %+v", hits)
	}
}

func TestIndexedSearchMemoryFilterAndCursor(t *testing.T) {
	store, _ := workspaceStore(t)
	owner := Files{Store: store, Account: "one"}
	const query = "memoryfinder"
	const body = "---\ntitle: A long-term memory\ndescription: Release history\ntags: [" + query + "]\n---\nThe first release."
	for i := 0; i < 14; i++ {
		name := fmt.Sprintf("%s/note-%02d.md", IndexRoot, i)
		if err := owner.namespace().Write(t.Context(), name, []byte(body), 0600, false, false); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range []string{MemoryPath, SpaceRoot + "/fixture.txt"} {
		if err := owner.namespace().Write(t.Context(), name, []byte(query), 0600, false, true); err != nil {
			t.Fatal(err)
		}
	}
	first, cursor := searchToolPage(t, owner, searchInput{Kind: "memory", Query: query})
	if len(first) != 12 || cursor == "" {
		t.Fatalf("first filtered page: %+v, %q", first, cursor)
	}
	second, next := searchToolPage(t, owner, searchInput{Kind: "memory", Query: query, Cursor: cursor})
	if len(second) != 2 || next != "" {
		t.Fatalf("second filtered page: %+v, %q", second, next)
	}
	seen := make(map[string]bool)
	for _, hit := range append(first, second...) {
		if seen[hit.Path] || hit.Kind != "file" || hit.EntryKind != "memory" || hit.Title != "A long-term memory" || hit.Description != "Release history" || !slices.Equal(hit.Tags, []string{query}) {
			t.Fatalf("unexpected memory hit: %+v", hit)
		}
		seen[hit.Path] = true
	}
	for _, input := range []searchInput{
		{Kind: "unsupported", Query: query},
		{Query: query, Cursor: cursor},
		{Kind: "skill", Query: query, Cursor: cursor},
		{Kind: "memory", Path: IndexRoot, Query: query, Cursor: cursor},
		{Kind: "memory", Query: "release", Cursor: cursor},
	} {
		if result := invoke(t, owner.Tools().Search(), input); !result.IsError {
			t.Fatalf("accepted invalid search %+v: %+v", input, result)
		}
	}
	private := owner
	private.HideMemory = true
	for _, files := range []Files{private, {Store: store, Account: "two"}} {
		if hits, _ := searchToolPage(t, files, searchInput{Kind: "memory", Query: query}); len(hits) != 0 {
			t.Fatalf("private memory exposed: %+v", hits)
		}
		if result := invoke(t, files.Tools().Search(), searchInput{Kind: "memory", Query: query, Cursor: cursor}); !result.IsError {
			t.Fatalf("accepted unavailable cursor: %+v", result)
		}
	}
	if hits, _ := searchToolPage(t, owner, searchInput{Query: query, Path: MemoryPath}); len(hits) != 0 {
		t.Fatalf("important memory body matched: %+v", hits)
	}
	if hits, _ := searchToolPage(t, owner, searchInput{Query: "MEMORY.md", Path: MemoryPath}); len(hits) != 1 || hits[0].Path != "local://"+MemoryPath || hits[0].Kind != "file" {
		t.Fatalf("important memory search changed: %+v", hits)
	}
}

func searchToolPage(t *testing.T, files Files, input searchInput) ([]searchResultHit, string) {
	t.Helper()
	result := invoke(t, files.Tools().Search(), input)
	var page struct {
		Hits   []searchResultHit `json:"hits"`
		Cursor string            `json:"next_cursor"`
	}
	if err := json.Unmarshal([]byte(result.Content), &page); result.IsError || err != nil {
		t.Fatalf("search %+v failed: %+v, %v", input, result, err)
	}
	return page.Hits, page.Cursor
}
