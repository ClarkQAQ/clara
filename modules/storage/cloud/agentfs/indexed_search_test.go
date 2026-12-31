package agentfs

import (
	"bytes"
	"encoding/json"
	"fmt"
	"image"
	"image/png"
	"path"
	"slices"
	"strings"
	"testing"

	"clara/internal/selected/sharing/cloud"
	"clara/internal/selected/storage/cloud"
	"clara/internal/testutil/sharefixture"
)

func TestSearchSharedSkillAndImageMetadata(t *testing.T) {
	store, _ := workspaceStore(t)
	ctx := t.Context()
	owner := Files{Store: store, Account: "one"}
	reader := Files{Store: store, Account: "two"}
	dir, err := store.CreateLibraryNode(ctx, owner.Account, "folder", "search fixture", "root")
	if err != nil {
		t.Fatal(err)
	}
	skill := MountRoot + "/search fixture/brief"
	sticker := MountRoot + "/search fixture/wave.png"
	var icon bytes.Buffer
	if err := png.Encode(&icon, image.NewRGBA(image.Rect(0, 0, 1, 1))); err != nil {
		t.Fatal(err)
	}
	if _, err := store.CreateSkill(ctx, owner.Account, dir.ID, "brief", []byte("---\nname: Briefing\ndescription: Editorial fixture\ntags: [planning]\n---\nPrepare a project brief.")); err != nil {
		t.Fatal(err)
	}
	if err := store.Write(ctx, owner.Account, "/search fixture/wave.png", icon.Bytes(), 0600, false, false); err != nil {
		t.Fatal(err)
	}
	imageEntry, err := owner.namespace().Stat(ctx, sticker)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := owner.namespace().PatchMeta(ctx, sticker, map[string]any{
		"title": "Waving hand", "description": "Friendly reaction", "tags": []string{"wave", "你好"},
	}, imageEntry.MetaRevision); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		kind, mode, query, target, title, description string
		tags                                          []string
	}{
		{"skill", "directory", "Editorial", skill, "brief", "Editorial fixture", []string{"planning"}},
		{"", "file", "你好", sticker, "Waving hand", "Friendly reaction", []string{"wave", "你好"}},
	} {
		t.Run(tc.kind, func(t *testing.T) {
			hits, next := searchToolPage(t, owner, searchInput{Type: tc.kind, Query: tc.query})
			if len(hits) != 1 || next != "" {
				t.Fatalf("search returned %+v, %q", hits, next)
			}
			hit := hits[0]
			if hit.Path != (Target{Scheme: "local", Path: tc.target}).String() || hit.Kind != tc.mode || hit.Type != tc.kind || hit.Title != tc.title || hit.Description != tc.description || !slices.Equal(hit.Tags, tc.tags) {
				t.Fatalf("unexpected hit: %+v", hit)
			}
		})
	}
	pack, err := owner.namespace().Stat(ctx, path.Dir(skill))
	if err != nil {
		t.Fatal(err)
	}
	input := searchInput{Path: SharedRoot, Type: "skill", Query: "Editorial"}
	link := sharefixture.Create(t, ctx, store, owner.Account, sharing.ShareTarget{EntryID: pack.ID}, blob.ShareViewer)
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
	const body = "---\ntype: memory\ndescription: Release history\ntags: [" + query + "]\n---\nThe first release."
	for i := 0; i < 14; i++ {
		name := fmt.Sprintf("%s/note-%02d.md", MountRoot, i)
		if err := owner.namespace().Write(t.Context(), name, []byte(body), 0600, false, false); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range []string{MemoryPath, MountRoot + "/fixture.txt"} {
		if err := owner.namespace().Write(t.Context(), name, []byte(query), 0600, false, true); err != nil {
			t.Fatal(err)
		}
	}
	first, cursor := searchToolPage(t, owner, searchInput{Type: "memory", Query: query})
	if len(first) != 12 || cursor == "" {
		t.Fatalf("first filtered page: %+v, %q", first, cursor)
	}
	second, next := searchToolPage(t, owner, searchInput{Type: "memory", Query: query, Cursor: cursor})
	if len(second) != 2 || next != "" {
		t.Fatalf("second filtered page: %+v, %q", second, next)
	}
	seen := make(map[string]bool)
	for _, hit := range append(first, second...) {
		if seen[hit.Path] || hit.Kind != "file" || hit.Type != "memory" || !strings.HasPrefix(hit.Title, "note-") || hit.Description != "Release history" || !slices.Equal(hit.Tags, []string{query}) {
			t.Fatalf("unexpected memory hit: %+v", hit)
		}
		seen[hit.Path] = true
	}
	for _, input := range []searchInput{

		{Query: query, Cursor: cursor},
		{Type: "skill", Query: query, Cursor: cursor},
		{Type: "memory", Path: MountRoot, Query: query, Cursor: cursor},
		{Type: "memory", Query: "release", Cursor: cursor},
	} {
		if result := invoke(t, owner.Tools().Search(), input); !result.IsError {
			t.Fatalf("accepted invalid search %+v: %+v", input, result)
		}
	}
	all, next := searchToolPage(t, owner, searchInput{Type: "memory"})
	if len(all) != 12 || next == "" {
		t.Fatalf("empty-query search: %+v, %q", all, next)
	}
	rest, end := searchToolPage(t, owner, searchInput{Type: "memory", Cursor: next})
	if len(rest) != 2 || end != "" {
		t.Fatalf("empty-query continuation: %+v, %q", rest, end)
	}
	for _, files := range []Files{{Store: store, Account: "two"}} {
		if hits, _ := searchToolPage(t, files, searchInput{Type: "memory", Query: query}); len(hits) != 0 {
			t.Fatalf("private memory exposed: %+v", hits)
		}
		if result := invoke(t, files.Tools().Search(), searchInput{Type: "memory", Query: query, Cursor: cursor}); !result.IsError {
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
