package blob

import (
	"errors"
	"fmt"
	"io/fs"
	"slices"
	"testing"

	"clara/internal/db/ent"
)

func TestFileSearchPaginationBeyondLegacyLimit(t *testing.T) {
	s, db := testLibrary(t, 0)
	ctx := t.Context()
	const count = 523
	var want []string
	var rows []*ent.FileCreate
	for i := range count {
		name := fmt.Sprintf("/project/nested/report-%02d-%03d.pdf", 10-i/50, i)
		want = append(want, name)
		rows = append(rows, db.File.Create().SetAccountID("one").SetPath([]byte(name)).
			SetMode(0644).SetModifiedAt(100-int64(i/50)))
	}
	for batch := range slices.Chunk(rows, fileBatchSize) {
		if err := db.File.CreateBulk(batch...).Exec(ctx); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range []string{"/project-sibling/report.pdf", "/project/other.pdf"} {
		if err := s.Write(ctx, "one", name, []byte("report"), 0600, true, false); err != nil {
			t.Fatal(err)
		}
	}
	legacy, next, err := s.SearchFiles(ctx, "one", "/project", "report", "", 0)
	if err != nil || len(legacy) != 500 || next == "" {
		t.Fatalf("legacy search: %d rows, cursor %q, %v", len(legacy), next, err)
	}
	end, next, err := s.SearchFiles(ctx, "one", "/project", "report", next, 0)
	if err != nil || len(end) != count-500 || next != "" || end[0].Path != want[500] {
		t.Fatalf("default continuation: %d rows, cursor %q, %v", len(end), next, err)
	}
	all, err := s.Search(ctx, "one", "/project", "report")
	if err != nil || len(all) != count || all[count-1].Path != want[count-1] {
		t.Fatalf("all results: %d rows, %v", len(all), err)
	}
	cursor := ""
	for offset, limit := 0, 3; offset < count; limit = 20 {
		page, next, err := s.SearchFiles(ctx, "one", "/project", " REPORT ", cursor, limit)
		if err != nil || len(page) != limit {
			t.Fatalf("offset %d: %d results, %v", offset, len(page), err)
		}
		for _, item := range page {
			if item.Path != want[offset] {
				t.Fatalf("result %d = %q, want %q", offset, item.Path, want[offset])
			}
			offset++
		}
		if (next == "") != (offset == count) {
			t.Fatalf("unexpected cursor after %d results: %q", offset, next)
		}
		if cursor == "" {
			for _, scope := range [][3]string{{"two", "/project", "report"}, {"one", "/", "report"}, {"one", "/project", "other"}} {
				if _, _, err := s.SearchFiles(ctx, scope[0], scope[1], scope[2], next, 20); !errors.Is(err, fs.ErrInvalid) {
					t.Fatalf("reused cursor for %q: %v", scope, err)
				}
			}
		}
		cursor = next
	}
}

func TestFileSearchDirectoryAndBytePaths(t *testing.T) {
	s, _ := testLibrary(t, 0)
	ctx := t.Context()
	for _, path := range []string{"/project/a/note", "/project/\xffReport", "/project/\xfeReport"} {
		if err := s.Write(ctx, "one", path, []byte("body"), 0600, true, false); err != nil {
			t.Fatal(err)
		}
	}
	for _, term := range []string{"", "report"} {
		legacy, err := s.Search(ctx, "one", "/project", term)
		if err != nil || len(legacy) == 0 {
			t.Fatalf("legacy %q search: %+v, %v", term, legacy, err)
		}
		var cursor string
		for i, want := range legacy {
			page, next, err := s.SearchFiles(ctx, "one", "/project", term, cursor, 1)
			if err != nil || len(page) != 1 || page[0].Path != want.Path || (next == "") != (i == len(legacy)-1) {
				t.Fatalf("page %d for %q: %+v, %q, %v", i, term, page, next, err)
			}
			cursor = next
		}
	}
	if got, _, err := s.SearchFiles(ctx, "one", "/project", "project", "", 3); err != nil || len(got) != 0 {
		t.Fatalf("matched the search root: %+v, %v", got, err)
	}
	for _, limit := range []int{-1, 501} {
		if _, _, err := s.SearchFiles(ctx, "one", "/project", "report", "", limit); !errors.Is(err, fs.ErrInvalid) {
			t.Fatalf("limit %d: %v", limit, err)
		}
	}
}

func TestProjectSearchUsesRelativeIndexedPathsWithoutObjectReads(t *testing.T) {
	store, backend := blobCacheFixture(t)
	ctx := t.Context()
	const root = "/工作/Project_100%"
	for _, name := range []string{"/Notes/Report.txt", "/Notes/100%.md", "/100x.md", "/Ä.txt", "/a_b.txt"} {
		if err := store.Write(ctx, "one", root+name, []byte("report"), 0600, true, false); err != nil {
			t.Fatal(err)
		}
	}
	before := backend.opens.Load()
	for term, want := range map[string]string{
		"project": "", "工作": "", "ä": "", "notes/rep": "/Notes/Report.txt",
		"_": "/a_b.txt", "100%": "/Notes/100%.md", "Ä": "/Ä.txt",
	} {
		results, next, err := store.SearchFiles(ctx, "one", root, term, "", 1)
		if err != nil || next != "" {
			t.Fatalf("%q: %v, next %q", term, err, next)
		}
		if want == "" && len(results) == 0 {
			continue
		}
		if want == "" || len(results) != 1 || results[0].Path != root+want || results[0].Size != 6 || results[0].ID == "" {
			t.Fatalf("%q: got %+v, want %q", term, results, want)
		}
	}
	if got := backend.opens.Load() - before; got != 0 {
		t.Fatalf("project search opened %d objects", got)
	}
}
