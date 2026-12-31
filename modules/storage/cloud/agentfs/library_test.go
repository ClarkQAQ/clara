package agentfs

import (
	"errors"
	"io/fs"
	"strings"
	"testing"

	"clara/internal/selected/sharing/cloud"
	"clara/internal/selected/storage/cloud"
	"clara/internal/testutil/sharefixture"
	"clara/pkg/model"
	"clara/pkg/tool"
)

func TestWriteAndCopyUsePhysicalPaths(t *testing.T) {
	ctx := t.Context()
	store, _ := workspaceStore(t)
	files := Files{Store: store, Account: "one", Cwd: "local:///mnt/projects"}
	tools := files.Tools()
	for _, item := range []tool.Tool{tools.Write(), tools.Copy(), tools.Search()} {
		if item.Info().Parameters["kind"] != nil {
			t.Fatalf("legacy kind on %s", item.Info().Name)
		}
	}
	for _, folder := range []string{"/projects", "/shared", "/index", "/space", "/files", "/account", "/project", "/stickers", "/skills"} {
		if err := store.Mkdir(ctx, "one", folder, 0755, false); err != nil {
			t.Fatal(err)
		}
		if err := files.namespace().Write(ctx, "/mnt"+folder+"/note.md", []byte("body"), 0600, false, false); err != nil {
			t.Fatal(err)
		}
		if b, err := store.Read(ctx, "one", folder+"/note.md"); err != nil || string(b) != "body" {
			t.Fatalf("hidden physical folder: %q %v", folder, err)
		}
	}
	if result := invoke(t, tools.Write(), map[string]string{"path": "notes/page.md", "content": "---\ntype: page\n---\nbody-needle"}); result.IsError {
		t.Fatal(result.Content)
	}
	if result := invoke(t, tools.Copy(), map[string]string{"from": "notes/page.md", "to": "other/page.md"}); result.IsError {
		t.Fatal(result.Content)
	}
	if hits, _ := searchToolPage(t, files, searchInput{Type: "page"}); len(hits) != 2 {
		t.Fatalf("missing pages: %+v", hits)
	}
	if hits, _ := searchToolPage(t, files, searchInput{Query: "body-needle"}); len(hits) != 0 {
		t.Fatalf("indexed body: %+v", hits)
	}
	grep := invoke(t, tools.Grep(), map[string]any{"query": "body-needle", "include": []string{"*.md"}})
	if grep.IsError || strings.Count(grep.Content, "body-needle") != 2 {
		t.Fatalf("grep: %+v", grep)
	}
	dir, err := store.Stat(ctx, "one", "/projects")
	if err != nil {
		t.Fatal(err)
	}
	link := sharefixture.Create(t, ctx, store, "one", sharing.ShareTarget{EntryID: dir.ID}, blob.ShareViewer)
	sharefixture.Accept(t, ctx, store, "two", link)
	other := Files{Store: store, Account: "two", Cwd: "local:///shared/" + dir.ID}
	input := model.ToolCall{Input: `{"path":"notes/new.md","content":"---\ntype: memory\n---\nshared content"}`}
	if result, err := other.Tools().Write().Run(ctx, input); err == nil && !result.IsError {
		t.Fatal("viewer wrote shared memory")
	}
	if _, err := store.UpdateMember(ctx, "one", dir.ID, "two", blob.ShareEditor); err != nil {
		t.Fatal(err)
	}
	if result, err := other.Tools().Write().Run(ctx, input); err != nil || result.IsError {
		t.Fatalf("editor could not write: %+v %v", result, err)
	}
	grep = invoke(t, other.Tools().Grep(), map[string]string{"query": "shared content"})
	if grep.IsError || !strings.Contains(grep.Content, "/shared/"+dir.ID+"/notes/new.md") {
		t.Fatalf("shared grep: %+v", grep)
	}
	if err := store.RemoveMember(ctx, "one", dir.ID, "two"); err != nil {
		t.Fatal(err)
	}
	if _, err := other.namespace().Stat(ctx, SharedRoot+"/"+dir.ID+"/notes/new.md"); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("revoked share: %v", err)
	}
}
