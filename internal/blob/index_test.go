package blob

import (
	"errors"
	"fmt"
	"io/fs"
	"strings"
	"testing"

	"clara-cloud/internal/db"
)

func TestIndexSearchSharesTheDocumentTree(t *testing.T) {
	files, database := testLibrary(t, 0)
	store := files.Scope(Index)
	ctx := t.Context()
	const filename = "/项目/日程.md"
	const duplicate = "/日程副本.MD"
	const doc = "---\nname: 项目计划\ndescription: Design review\ntags: [偏好, planning]\n---\n# Ignored title\n包含长期记忆，以及 alpha beta 与 \"gamma\"。"
	write := func(owner, name, body string) {
		t.Helper()
		if err := store.Write(ctx, owner, name, []byte(body), 0600, true, true); err != nil {
			t.Fatal(err)
		}
	}
	write("one", filename, doc)
	write("two", filename, doc)
	write("one", "/other.md", "# Another topic\n记忆")
	if err := files.Write(ctx, "one", "/ordinary.md", []byte(doc), 0600, false, false); err != nil {
		t.Fatal(err)
	}
	search := func(owner, root, term string, want int) []IndexDocument {
		t.Helper()
		page, err := store.SearchIndex(ctx, owner, root, term, "")
		if err != nil || len(page.Files) != want || page.NextCursor != "" {
			t.Fatalf("search %q/%q/%q = %+v, %v", owner, root, term, page, err)
		}
		return page.Files
	}
	for _, term := range []string{"长期记忆", "记忆", "忆", "alpha beta", "\"gamma\"", "design review", "planning", "日程"} {
		hits := search("one", "/项目", term, 1)
		item := hits[0]
		if item.Path != filename || item.Name != "项目计划" || item.Description != "Design review" || len(item.Tags) != 2 || item.Revision == "" {
			t.Fatalf("metadata for %q: %+v", term, item)
		}
	}
	search("one", "/", "记忆", 2)
	search("one", "/", "alpha beta", 1)
	if after := search("one", "/", "长期记忆", 1)[0]; !strings.Contains(after.Snippet, "长期记忆") {
		t.Fatalf("missing matching snippet: %+v", after)
	}
	for _, move := range []func() error{
		func() error { return store.Rename(ctx, "one", filename, "/invalid.txt") },
		func() error { return store.RenameReplacing(ctx, "one", filename, "/invalid.txt") },
		func() error { return store.Copy(ctx, "one", filename, "/invalid.txt") },
	} {
		if err := move(); !errors.Is(err, fs.ErrInvalid) {
			t.Fatalf("invalid extension accepted: %v", err)
		}
	}
	if err := store.Copy(ctx, "one", filename, duplicate); err != nil {
		t.Fatal(err)
	}
	search("one", "/", "alpha beta", 2)
	if err := store.Rename(ctx, "one", "/项目", "/renamed"); err != nil {
		t.Fatal(err)
	}
	search("one", "/renamed", "alpha beta", 1)
	if err := store.Remove(ctx, "one", "/renamed", true); err != nil {
		t.Fatal(err)
	}
	search("one", "/", "alpha beta", 1)
	write("one", duplicate, "+++\r\ntitle = \"Updated metadata\"\r\ndescription = \"Updated description\"\r\ntags = [\"updated\"]\r\n+++\r\nreplacement")
	search("one", "/", "alpha beta", 0)
	updated := search("one", "/", "replacement", 1)[0]
	if updated.Name != "Updated metadata" || updated.Description != "Updated description" || len(updated.Tags) != 1 || updated.Tags[0] != "updated" {
		t.Fatalf("TOML metadata not applied: %+v", updated)
	}
	search("two", "/", "alpha beta", 1)
	search("two", "/", "replacement", 0)
	if err := store.Remove(ctx, "two", filename, false); err != nil {
		t.Fatal(err)
	}
	var count int
	if err := database.For(db.Files).QueryRowContext(ctx, `SELECT count(*) FROM index_documents_fts WHERE index_documents_fts MATCH '"alpha beta"'`).Scan(&count); err != nil || count != 0 {
		t.Fatalf("unreferenced content still indexed: %d %v", count, err)
	}
}

func TestIndexPaginationVersionsAndValidation(t *testing.T) {
	files, _ := testLibrary(t, 1024)
	store := files.Scope(Index)
	ctx := t.Context()
	for i := range indexPageSize + 1 {
		name := fmt.Sprintf("/doc-%03d.md", i)
		if err := store.Write(ctx, "one", name, []byte("记忆"), 0600, false, false); err != nil {
			t.Fatal(err)
		}
	}
	for _, term := range []string{"", "记忆", "doc"} {
		first, err := store.SearchIndex(ctx, "one", "/", term, "")
		if err != nil || len(first.Files) != indexPageSize || first.NextCursor == "" {
			t.Fatalf("first page search %q = %+v, %v", term, first, err)
		}
		second, err := store.SearchIndex(ctx, "one", "/", term, first.NextCursor)
		name := fmt.Sprintf("/doc-%03d.md", indexPageSize)
		if err != nil || len(second.Files) != 1 || second.NextCursor != "" || second.Files[0].Path != name {
			t.Fatalf("second page search %q = %+v, %v", term, second, err)
		}
		if _, err := store.SearchIndex(ctx, "two", "/", term, first.NextCursor); !errors.Is(err, fs.ErrInvalid) {
			t.Fatalf("foreign cursor accepted: %v", err)
		}
	}
	const name = "/doc-000.md"
	old, revision, err := store.ReadVersion(ctx, "one", name)
	if err != nil || string(old) != "记忆" || revision == "" {
		t.Fatalf("initial revision: %q %q %v", old, revision, err)
	}
	unchanged, current, err := store.ReadChanged(ctx, "one", name, revision)
	if err != nil || unchanged != nil || current != revision {
		t.Fatalf("unchanged revision: %q %q %v", unchanged, current, err)
	}
	if err := store.WriteIfMatch(ctx, "one", name, []byte("added"), 0600, false, revision); err != nil {
		t.Fatal(err)
	}
	if err := store.WriteIfMatch(ctx, "one", name, []byte("stale"), 0600, false, revision); !errors.Is(err, ErrVersionConflict) {
		t.Fatalf("stale write: %v", err)
	}
	for _, input := range []struct {
		name string
		body []byte
	}{
		{"/bad.txt", nil}, {"/bad.md", []byte{0}}, {"/bad.md", []byte{255}}, {"/bad\nname.md", nil},
	} {
		if err := store.Write(ctx, "one", input.name, input.body, 0600, false, false); !errors.Is(err, fs.ErrInvalid) {
			t.Fatalf("invalid document %q accepted: %v", input.name, err)
		}
	}
	if err := store.Write(ctx, "one", "/over.md", []byte(strings.Repeat("z", 1025)), 0600, false, false); !errors.Is(err, ErrQuota) {
		t.Fatalf("account quota bypassed: %v", err)
	}
}
