package blob

import (
	"archive/zip"
	"bytes"
	"errors"
	"fmt"
	"io"
	"strings"
	"testing"

	"clara/internal/audit"
	"clara/internal/runtimesettings"
)

func TestFileKindSniffing(t *testing.T) {
	for body, want := range map[string]string{
		"%PDF-1.7":                 "pdf",
		"text":                     "text",
		"\x89PNG\r\n\x1a\n":        "image",
		"OggS\x00":                 "audio",
		"fLaC":                     "audio",
		"\xff\xfb\x90\x00":         "audio",
		"\x00\x00\x00\x0cftypisom": "video",
		"\x00\x00\x00\x0cftypM4A ": "audio",
		"\x00\x00\x00\x0cftypavif": "image",
		"\x00\x00\x00\x00":         "",
		"\xff\xfea\x00":            "text",
	} {
		if got := FileKind([]byte(body)); got != want {
			t.Errorf("%q classified as %q, want %q", body, got, want)
		}
	}
}

func TestOfficeAndIndexContentLimits(t *testing.T) {
	store, database := testLibrary(t, 0)
	ctx := t.Context()
	initial := runtimesettings.Defaults()
	initial.Storage.MaxFileBytes = 128
	initial.Overrides.TextBytes = 2 << 20
	initial.Overrides.OfficeBytes = 4096
	settings, err := runtimesettings.OpenWithDefaults(ctx, database, initial)
	if err != nil {
		t.Fatal(err)
	}
	store.UseRuntimeSettings(settings)
	for _, part := range []string{"word/document.xml", "ppt/presentation.xml", "xl/workbook.xml", "data.xml"} {
		var body bytes.Buffer
		out := zip.NewWriter(&body)
		for _, path := range []string{"[Content_Types].xml", part} {
			if _, err := out.Create(path); err != nil {
				t.Fatal(err)
			}
		}
		if err := out.Close(); err != nil {
			t.Fatal(err)
		}
		expected := "office"
		if part == "data.xml" {
			expected = ""
		}
		if FileKind(body.Bytes()) != expected {
			t.Fatalf("%s: %q", part, FileKind(body.Bytes()))
		}
		_, err := store.WriteStream(ctx, "one", "/raw.docx", &body, 0600, false, true, "")
		if expected == "" && !errors.Is(err, ErrTreeLimit) || expected != "" && err != nil {
			t.Fatalf("%s: %v", part, err)
		}
	}
	index := store.Scope(Index)
	text := "---\nname: Large document\n---\n" + strings.Repeat("x", 1<<20) + " end"
	if _, err := index.WriteStream(ctx, "one", "/large.md", strings.NewReader(text), 0600, false, false, ""); err != nil {
		t.Fatal(err)
	}
	if data, err := index.Read(ctx, "one", "/large.md"); err != nil || string(data) != text {
		t.Fatalf("stored %d bytes, %v", len(data), err)
	}
	if page, err := index.SearchIndex(ctx, "one", "/", "large", ""); err != nil || len(page.Files) != 1 || page.Files[0].Name != "Large document" {
		t.Fatalf("metadata = %+v, %v", page.Files, err)
	}
}

func TestTreeExportIgnoresImportBatchSize(t *testing.T) {
	store, database := testLibrary(t, 0)
	ctx := t.Context()
	settings, err := runtimesettings.Open(ctx, database)
	if err != nil {
		t.Fatal(err)
	}
	store.UseRuntimeSettings(settings)
	pack, err := store.CreatePack(ctx, "one", SkillPacks, "Writing")
	if err != nil {
		t.Fatal(err)
	}
	skills := store.Scope(SkillPacks)
	const root = "/Writing/sample"
	version, err := skills.ReplaceTree(ctx, "one", root, []TreeFile{{Path: "/SKILL.md", Body: []byte("hello"), Mode: 0600}, {Path: "/file", Body: []byte("world"), Mode: 0600}}, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := settings.Update(ctx, audit.Actor{Identity: "admin"}, 0, func(next *runtimesettings.Values) error {
		next.Overrides.TreeEntries = 2
		next.Overrides.TreeBytes = 5
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := skills.ReplaceTree(ctx, "one", root, []TreeFile{{Path: "/SKILL.md", Body: []byte("larger"), Mode: 0600}}, version); !errors.Is(err, ErrTreeLimit) {
		t.Fatalf("overflow: %v", err)
	}
	versions, err := store.PackTreeVersions(ctx, "one", pack.ID, []string{"/sample"})
	if err != nil || versions["/sample"] != version {
		t.Fatalf("changed tree: %v, %v", versions, err)
	}
	var result bytes.Buffer
	err = store.VisitPackTreeContentVersion(ctx, "one", pack.ID, []string{"/sample"}, TreeContentRevision(versions), func(_ string, entry Entry, body io.Reader) error {
		if body == nil {
			return nil
		}
		_, err := io.Copy(&result, body)
		return err
	})
	if err != nil || result.String() != "helloworld" {
		t.Fatalf("export %q: %v", result.String(), err)
	}
}

func TestSearchAcrossManyRootsAndTerms(t *testing.T) {
	store, _ := testLibrary(t, 0)
	ctx := t.Context()
	terms := make([]string, 125)
	for i := range terms {
		terms[i] = fmt.Sprintf("word%d", i)
	}
	query := strings.Join(terms, " ")
	if _, _, err := store.SearchFiles(ctx, "one", "/", query, "", 1); err != nil {
		t.Fatal(err)
	}
	if _, _, err := store.ListConversationFiles(ctx, "one", query, "", 1); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"first", "second"} {
		if err := store.Write(ctx, "one", "/"+name+".md", []byte("---\ndescription: "+query+"\n---\n"), 0600, false, false); err != nil {
			t.Fatal(err)
		}
	}
	var roots []SearchRoot
	for range 1025 {
		roots = append(roots, SearchRoot{Account: "one", Scope: Space, Path: "/", Virtual: "/"})
	}
	first, err := store.SearchNodes(ctx, "one", roots, query, "", 1)
	if err != nil || len(first.Hits) != 1 || first.NextCursor == "" {
		t.Fatalf("first matches: %+v, %v", first, err)
	}
	last, err := store.SearchNodes(ctx, "one", roots, query, first.NextCursor, 1)
	if err != nil || len(last.Hits) != 1 || last.NextCursor != "" || first.Hits[0].ID == last.Hits[0].ID {
		t.Fatalf("last matches: %+v, %v", last, err)
	}
}
