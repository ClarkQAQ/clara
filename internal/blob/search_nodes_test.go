package blob

import (
	"slices"
	"strings"
	"testing"

	"clara/internal/db/ent"
	"clara/internal/db/ent/file"
	"clara/internal/db/ent/storageterm"
)

func TestFileMetadataSearchLifecycle(t *testing.T) {
	s, db := testLibrary(t, 0)
	ctx := t.Context()
	const label = "---\ntype: Manual\ntitle: Release\ndescription: Schedule\ntags: [rollout]\nunknown: ignoredfield\n---\n"
	const name = "/handbook/guide.MD"
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	roots := []SearchRoot{{Account: "one", Scope: Space, Path: "/", Virtual: "/"}}
	expect := func(query string, count int) {
		t.Helper()
		page, err := s.SearchNodes(ctx, "one", roots, query, "", 10)
		if err != nil || len(page.Hits) != count {
			t.Fatalf("query %q: got %+v, %v", query, page, err)
		}
		for _, hit := range page.Hits {
			if hit.Snippet != "" {
				t.Fatalf("unexpected body snippet: %q", hit.Snippet)
			}
		}
	}
	write := func(body string) {
		t.Helper()
		_, err := s.WriteStream(ctx, "one", name, strings.NewReader(body), 0600, true, true, "")
		check(err)
	}
	write(label + "# privateheading\n" + strings.Repeat("bodyonly ", 50000))
	_, err := s.PatchMeta(ctx, "one", name, map[string]any{"labels": map[string]any{"team": "infra"}}, 0)
	check(err)
	node, err := db.File.Query().Where(filePath(name)).Only(ctx)
	check(err)
	if len(node.OkfHeader) > documentFrontmatterLimit || strings.Contains(node.OkfHeader, "ignoredfield") || strings.Contains(node.OkfHeader, "bodyonly") {
		t.Fatalf("unexpected file cache: %d bytes", len(node.OkfHeader))
	}
	for _, query := range []string{"Manual", "Release", "Schedule", "rollout", "infra", "guide", "handbook guide"} {
		expect(query, 1)
	}
	for _, query := range []string{"bodyonly", "privateheading", "ignoredfield", "team", "labels"} {
		expect(query, 0)
	}
	postings := func() []int {
		t.Helper()
		ids, err := db.StorageTerm.Query().Where(storageterm.NodeIDEQ(node.ID)).Order(ent.Asc(storageterm.FieldID)).IDs(ctx)
		check(err)
		return ids
	}
	original := postings()
	write(label + "newbody")
	if !slices.Equal(postings(), original) {
		t.Fatal("body update rewrote search terms")
	}
	expect("newbody", 0)
	check(s.Copy(ctx, "one", name, "/copy.md"))
	check(s.Rename(ctx, "one", "/copy.md", "/moved.md"))
	expect("rollout", 2)
	expect("copy", 0)
	expect("moved", 1)
	write("+++\ntitle = 'Another'\n+++\nrollout")
	expect("rollout", 1)
	expect("Another", 1)
	write("---\ntitle: malformed\n" + strings.Repeat("x", documentFrontmatterLimit) + "\n---\n")
	expect("malformed", 0)
	expect("Another", 0)
	expect("infra", 2)
	if empty, err := db.File.Query().Where(file.IDEQ(node.ID), file.OkfHeaderEQ("")).Exist(ctx); err != nil || !empty {
		t.Fatalf("retained invalid header: %v, %v", empty, err)
	}
}

func TestSkillDirectoryMetadataFollowsManifest(t *testing.T) {
	store, _ := testLibrary(t, 0)
	ctx := t.Context()
	dir, err := store.CreateLibraryNode(ctx, "one", "folder", "Tools", "root")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = store.CreateLibrarySkill(ctx, "one", dir.ID, "brief"); err != nil {
		t.Fatal(err)
	}
	s := store.Scope(Space)
	const name = "/Tools/brief/SKILL.md"
	const moved = "/Tools/brief/other.md"
	check := func(err error, count int) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		page, err := store.LibraryList(ctx, "one", LibraryFilter{Category: "skills", Query: "editorial"})
		if err != nil || len(page.Entries) != count {
			t.Fatalf("directory results: %+v, %v", page, err)
		}
	}
	check(s.Write(ctx, "one", name, []byte("---\ntype: skill\ntags: [editorial]\n---\nDraft"), 0600, true, true), 1)
	check(s.Rename(ctx, "one", name, moved), 0)
	check(s.Rename(ctx, "one", moved, name), 1)
	check(s.Remove(ctx, "one", name, false), 0)
}
