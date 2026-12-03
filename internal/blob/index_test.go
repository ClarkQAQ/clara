package blob

import (
	"encoding/base64"
	"errors"
	"fmt"
	"io/fs"
	"strings"
	"testing"

	"clara/internal/db/ent/file"
	"clara/internal/db/ent/indexdocument"
)

func TestIndexSearchSharesRootDocuments(t *testing.T) {
	files, database := testLibrary(t, 0)
	store := files.Scope(Index)
	ctx := t.Context()
	const filename = "/\u9879\u76ee\u65e5\u7a0b.md"
	const duplicate = "/\u65e5\u7a0b\u526f\u672c.MD"
	const doc = "---\nname: \u9879\u76ee\u8ba1\u5212\ndescription: Design review\ntags: [\u504f\u597d, planning]\n---\n# Ignored title\n\u5305\u542b\u957f\u671f\u8bb0\u5fc6\uff0c\u4ee5\u53ca alpha beta \u4e0e \"gamma\"\u3002"
	write := func(owner, name, body string) {
		t.Helper()
		if err := store.Write(ctx, owner, name, []byte(body), 0600, true, true); err != nil {
			t.Fatal(err)
		}
	}
	write("one", filename, doc)
	write("two", filename, doc)
	write("one", "/other.md", "# Another topic\n\u8bb0\u5fc6")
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
	for _, term := range []string{"\u957f\u671f\u8bb0\u5fc6", "alpha beta", "\"gamma\"", "design review", "planning", "\u65e5\u7a0b"} {
		hits := search("one", "/", term, 1)
		item := hits[0]
		if item.Path != filename || item.Name != "\u9879\u76ee\u8ba1\u5212" || item.Description != "Design review" || len(item.Tags) != 2 || item.Revision == "" {
			t.Fatalf("metadata for %q: %+v", term, item)
		}
	}
	search("one", "/", "\u8bb0\u5fc6", 2)
	search("one", "/", "alpha beta", 1)
	if after := search("one", "/", "\u957f\u671f\u8bb0\u5fc6", 1)[0]; !strings.Contains(after.Snippet, "\u957f\u671f\u8bb0\u5fc6") {
		t.Fatalf("missing matching snippet: %+v", after)
	}
	for _, move := range []func() error{
		func() error { return store.Rename(ctx, "one", filename, "/invalid.txt") },
		func() error { return store.RenameReplacing(ctx, "one", filename, "/folder/invalid.md") },
		func() error { return store.Copy(ctx, "one", filename, "/folder/invalid.md") },
	} {
		if err := move(); !errors.Is(err, fs.ErrInvalid) {
			t.Fatalf("invalid destination accepted: %v", err)
		}
	}
	if err := store.Copy(ctx, "one", filename, duplicate); err != nil {
		t.Fatal(err)
	}
	search("one", "/", "alpha beta", 2)
	if err := store.Rename(ctx, "one", filename, "/renamed.md"); err != nil {
		t.Fatal(err)
	}
	if hits := search("one", "/", "renamed", 1); hits[0].Path != "/renamed.md" {
		t.Fatalf("unexpected renamed document: %+v", hits[0])
	}
	if err := store.Remove(ctx, "one", "/renamed.md", false); err != nil {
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
	if count, err := database.IndexDocument.Query().Where(indexdocument.SearchBodyContains("alpha beta")).Count(ctx); err != nil || count != 0 {
		t.Fatalf("unreferenced content still indexed: %d %v", count, err)
	}
}

func TestIndexPaginationVersionsAndValidation(t *testing.T) {
	files, _ := testLibrary(t, 1024)
	store := files.Scope(Index)
	ctx := t.Context()
	for i := range indexPageSize + 1 {
		name := fmt.Sprintf("/doc-%03d.md", i)
		if err := store.Write(ctx, "one", name, []byte("\u8bb0\u5fc6"), 0600, false, false); err != nil {
			t.Fatal(err)
		}
	}
	for _, term := range []string{"", "\u8bb0\u5fc6", "doc"} {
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
	first, err := store.ListIndexPage(ctx, "one", "", 1)
	if err != nil || len(first.Files) != 1 || first.Files[0].Path != "/doc-000.md" || first.NextCursor == "" {
		t.Fatalf("small first page = %+v, %v", first, err)
	}
	second, err := store.ListIndexPage(ctx, "one", first.NextCursor, 2)
	if err != nil || len(second.Files) != 2 || second.Files[0].Path != "/doc-001.md" ||
		second.Files[1].Path != "/doc-002.md" || second.NextCursor == "" {
		t.Fatalf("small second page = %+v, %v", second, err)
	}
	for _, limit := range []int{-1, indexPageSize + 1} {
		if _, err := store.ListIndexPage(ctx, "one", "", limit); !errors.Is(err, fs.ErrInvalid) {
			t.Fatalf("invalid limit %d accepted: %v", limit, err)
		}
	}
	const name = "/doc-000.md"
	old, revision, err := store.ReadVersion(ctx, "one", name)
	if err != nil || string(old) != "\u8bb0\u5fc6" || revision == "" {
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
		{"/bad.txt", nil}, {"/folder/nested.md", nil}, {"/.md", nil},
		{"/bad.md", []byte{0}}, {"/bad.md", []byte{255}}, {"/bad\nname.md", nil},
	} {
		if err := store.Write(ctx, "one", input.name, input.body, 0600, true, false); !errors.Is(err, fs.ErrInvalid) {
			t.Fatalf("invalid document %q accepted: %v", input.name, err)
		}
	}
	if err := store.Write(ctx, "one", "/over.md", []byte(strings.Repeat("z", 1025)), 0600, false, false); !errors.Is(err, ErrQuota) {
		t.Fatalf("account quota bypassed: %v", err)
	}
}

func TestIndexHidesLegacyEntriesAndRejectsDirectoryOperations(t *testing.T) {
	files, database := testLibrary(t, 0)
	store := files.Scope(Index)
	ctx := t.Context()
	const visible = "/root.MD"
	const term = "archiveword"
	if err := store.Write(ctx, "one", visible, []byte(term), 0600, true, false); err != nil {
		t.Fatal(err)
	}
	root, err := database.File.Query().Where(file.KindEQ(string(Index)), file.PathEQ([]byte(visible))).Only(ctx)
	if err != nil {
		t.Fatal(err)
	}
	legacy := []struct {
		path string
		mode fs.FileMode
	}{
		{"/old.md", fs.ModeDir},
		{"/root.MD/nested.md", 0600},
		{"/.md", 0600},
		{"/legacy.txt", 0600},
	}
	var legacyIDs []int64
	for _, item := range legacy {
		node, err := database.File.Create().SetAccountID("one").SetKind(string(Index)).SetPath([]byte(item.path)).
			SetMode(int64(item.mode)).SetNillableDigest(root.Digest).SetModifiedAt(1).Save(ctx)
		if err != nil {
			t.Fatal(err)
		}
		legacyIDs = append(legacyIDs, node.ID)
		if err := database.StorageTerm.Create().SetNodeID(node.ID).SetTerm(term).SetWeight(8).Exec(ctx); err != nil {
			t.Fatal(err)
		}
	}
	if err := files.BackfillSearch(ctx); err != nil {
		t.Fatal(err)
	}
	if indexed, err := database.File.Query().Where(file.IDIn(legacyIDs...), file.SearchIndexedEQ(true)).Exist(ctx); err != nil || indexed {
		t.Fatalf("legacy entries indexed = %t, %v", indexed, err)
	}
	entries, err := store.List(ctx, "one", "/")
	if err != nil || len(entries) != 1 || entries[0].Path != visible {
		t.Fatalf("root entries = %+v, %v", entries, err)
	}
	for _, query := range []string{"", term} {
		page, err := store.SearchIndex(ctx, "one", "/", query, "")
		if err != nil || len(page.Files) != 1 || page.Files[0].Path != visible || page.NextCursor != "" {
			t.Fatalf("index query %q = %+v, %v", query, page, err)
		}
	}
	page, err := files.SearchNodes(ctx, "one", []SearchRoot{{Account: "one", Scope: Index, Path: "/", Virtual: "/mnt/index"}}, term, "", 1)
	if err != nil || len(page.Hits) != 1 || page.Hits[0].Path != "/mnt/index"+visible || page.NextCursor != "" {
		t.Fatalf("indexed nodes = %+v, %v", page, err)
	}
	if _, err := store.Stat(ctx, "one", "/old.md"); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("legacy folder stat: %v", err)
	}
	if _, err := store.SearchIndex(ctx, "one", "/old.md", term, ""); !errors.Is(err, fs.ErrInvalid) {
		t.Fatalf("legacy folder search: %v", err)
	}
	for _, parents := range []bool{false, true} {
		if err := store.Mkdir(ctx, "one", "/folder", 0755, parents); !errors.Is(err, fs.ErrPermission) {
			t.Fatalf("created memory directory: %v", err)
		}
	}
	if _, err := store.ReplaceTree(ctx, "one", "/new.md", []TreeFile{{Path: "/", Mode: fs.ModeDir}}, ""); !errors.Is(err, fs.ErrPermission) {
		t.Fatalf("created memory tree: %v", err)
	}
	if err := store.Remove(ctx, "one", visible, true); err != nil {
		t.Fatal(err)
	}
	if count, err := database.File.Query().Where(file.IDIn(legacyIDs...)).Count(ctx); err != nil || count != len(legacy) {
		t.Fatalf("legacy entries changed on root removal: %d, %v", count, err)
	}
}

func TestIndexSearchContinuesLegacyCursorInPathOrder(t *testing.T) {
	files, _ := testLibrary(t, 0)
	store := files.Scope(Index)
	ctx := t.Context()
	const term = "\u65c5\u884c\u6e05\u5355"
	for i := range 2 * indexPageSize {
		if err := store.Write(ctx, "one", fmt.Sprintf("/low-%03d.md", i), []byte(term), 0600, false, false); err != nil {
			t.Fatal(err)
		}
	}
	const firstRankedPath = "/z-first.md"
	const secondRankedPath = "/z-second.md"
	for _, name := range []string{firstRankedPath, secondRankedPath} {
		if err := store.Write(ctx, "one", name, []byte("---\ntitle: "+term+"\n---\n\u76f8\u5173\u5185\u5bb9"), 0600, false, false); err != nil {
			t.Fatal(err)
		}
	}

	search := func(cursor string) IndexPage {
		t.Helper()
		page, err := store.SearchIndex(ctx, "one", "/", term, cursor)
		if err != nil {
			t.Fatal(err)
		}
		return page
	}
	first := search("")
	if len(first.Files) != indexPageSize || first.Files[0].Path != firstRankedPath ||
		first.Files[1].Path != secondRankedPath || first.NextCursor == "" {
		t.Fatalf("first ranked page = %+v", first)
	}
	second := search(first.NextCursor)
	if len(second.Files) != indexPageSize || second.Files[0].Path != "/low-048.md" || second.NextCursor == "" {
		t.Fatalf("second ranked page = %+v", second)
	}
	last := search(second.NextCursor)
	if len(last.Files) != 2 || last.Files[0].Path != "/low-098.md" ||
		last.Files[1].Path != "/low-099.md" || last.NextCursor != "" {
		t.Fatalf("last ranked page = %+v", last)
	}

	key := indexCursorKey("one", "/", term)
	legacyCursor := base64.RawURLEncoding.EncodeToString([]byte(key + "/low-049.md"))
	legacy := search(legacyCursor)
	wantCursor := base64.RawURLEncoding.EncodeToString([]byte(key + "/low-099.md"))
	if len(legacy.Files) != indexPageSize || legacy.Files[0].Path != "/low-050.md" || legacy.NextCursor != wantCursor {
		t.Fatalf("legacy page = %+v", legacy)
	}
	last = search(legacy.NextCursor)
	if len(last.Files) != 2 || last.Files[0].Path != firstRankedPath ||
		last.Files[1].Path != secondRankedPath || last.NextCursor != "" {
		t.Fatalf("last legacy page = %+v", last)
	}

	for _, invalid := range []string{"v2:0:/low-049.md", "v2:6:/low-049.md", "v2:5:/../low-049.md", "/dir/low-049.md"} {
		cursor := base64.RawURLEncoding.EncodeToString([]byte(key + invalid))
		if _, err := store.SearchIndex(ctx, "one", "/", term, cursor); !errors.Is(err, fs.ErrInvalid) {
			t.Fatalf("invalid cursor %q accepted: %v", invalid, err)
		}
	}
	if _, err := store.SearchIndex(ctx, "one", "/", "\u65c5\u884c", first.NextCursor); !errors.Is(err, fs.ErrInvalid) {
		t.Fatalf("cursor reused with a different query: %v", err)
	}
}
