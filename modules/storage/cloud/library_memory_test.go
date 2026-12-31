package blob

import (
	"errors"
	"io/fs"
	"reflect"
	"strings"
	"testing"

	"clara/pkg/util/frontmatter"
)

func TestLibraryMemoryLegacyFrontmatter(t *testing.T) {
	for _, tc := range []struct {
		name, raw, header, title, body, description string
	}{
		{"plain", "Original markdown\n", "", "old", "Original markdown\n", ""},
		{"yaml", "\uFEFF---\r\nname: Legacy\r\ndescription: Existing\r\ntags: [original]\r\ntype: fact\r\ncustom: {nested: true}\r\n...\r\nOriginal markdown\n",
			"\uFEFF---\r\nname: Legacy\r\ndescription: Existing\r\ntags: [original]\r\ntype: fact\r\ncustom: {nested: true}\r\n...\r\n", "Legacy", "Original markdown\n", "Existing"},
		{"yaml multiline", "---\ntitle: Legacy\ndescription: |\n  First\n  ---\n  ...\n  Last\ntype: fact\ncustom: {nested: true}\n---\nMarkdown\n",
			"---\ntitle: Legacy\ndescription: |\n  First\n  ---\n  ...\n  Last\ntype: fact\ncustom: {nested: true}\n---\n", "Legacy", "Markdown\n", "First\n---\n...\nLast\n"},
		{"yaml indented close", "---\ntitle: Legacy\ndescription: Existing\ntype: fact\ncustom: {nested: true}\n  ---\nMarkdown\n",
			"---\ntitle: Legacy\ndescription: Existing\ntype: fact\ncustom: {nested: true}\n  ---\n", "Legacy", "Markdown\n", "Existing"},
		{"yaml indented close with Markdown rule", "---\ntitle: Legacy\ndescription: Existing\ntype: fact\ncustom: {nested: true}\n  ---\nMarkdown\n\n---\n",
			"---\ntitle: Legacy\ndescription: Existing\ntype: fact\ncustom: {nested: true}\n  ---\n", "Legacy", "Markdown\n\n---\n", "Existing"},
		{"toml", "+++\ntitle = 'Legacy'\ndescription = 'Existing'\ntags = ['original']\ntype = 'fact'\n[custom]\nnested = true\n+++\n",
			"+++\ntitle = 'Legacy'\ndescription = 'Existing'\ntags = ['original']\ntype = 'fact'\n[custom]\nnested = true\n+++\n", "Legacy", "", "Existing"},
		{"toml-multiline", "+++\ntitle = 'Legacy'\ndescription = '''\nBefore\n+++\nAfter'''\ntype = 'fact'\n[custom]\nnested = true\n+++\nOriginal markdown\n",
			"+++\ntitle = 'Legacy'\ndescription = '''\nBefore\n+++\nAfter'''\ntype = 'fact'\n[custom]\nnested = true\n+++\n", "Legacy", "Original markdown\n", "Before\n+++\nAfter"},
		{"broken", "---\ntitle: [Invalid\n---\nOriginal markdown", "", "old", "---\ntitle: [Invalid\n---\nOriginal markdown", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			const name = "/old.md"
			original := libraryMemoryView(LibraryEntry{Path: name}, []byte(tc.raw), "revision")
			if original.Title != tc.title || original.Markdown != tc.body || original.Description != tc.description {
				t.Fatalf("read memory: %+v", original)
			}
			bodyEdit := original.LibraryMemoryFields
			bodyEdit.Markdown += "Added\n"
			body, err := editLibraryMemory(tc.raw, name, bodyEdit, false)
			if err != nil || string(body) != tc.header+bodyEdit.Markdown {
				t.Fatalf("body edit changed existing header: %q, %v", body, err)
			}
			edit := LibraryMemoryFields{Title: "Renamed", Description: "New description\n---\ncontinued", Tags: []string{"one", "two"}, Markdown: tc.body}
			body, err = editLibraryMemory(tc.raw, name, edit, false)
			if err != nil {
				t.Fatal(err)
			}
			document, fields := frontmatter.Parse(string(body), documentFrontmatterLimit)
			got := readLibraryMemoryFields(document, fields, name)
			if !reflect.DeepEqual(got, edit) {
				t.Fatalf("memory edit lost fields: %+v", got)
			}
			if tc.header != "" && (fields["type"] != "fact" || !reflect.DeepEqual(fields["custom"], map[string]any{"nested": true})) {
				t.Fatalf("memory edit lost custom fields: %v", fields)
			}
			if strings.HasPrefix(tc.name, "toml") && !strings.HasPrefix(string(body), "+++\n") {
				t.Fatal("TOML encoding changed")
			}
		})
	}
}

func TestLibraryMemoryKeepsMarkdownSeparateFromFrontmatter(t *testing.T) {
	const name = "/plain.md"
	edit := LibraryMemoryFields{Title: "plain", Tags: []string{}, Markdown: "---\ntitle: A code sample\n---\n"}
	body, err := editLibraryMemory("", name, edit, false)
	if err != nil {
		t.Fatal(err)
	}
	document := libraryMemoryView(LibraryEntry{Path: name}, body, "")
	if !reflect.DeepEqual(document.LibraryMemoryFields, edit) {
		t.Fatalf("Markdown was consumed as metadata: %+v", document)
	}
}

func TestLibraryMemoryValidatesEditedFields(t *testing.T) {
	const name = "/legacy.md"
	legacy := strings.Repeat("旧", documentTitleLimit+1)
	raw := "---\ntitle: " + legacy + "\n---\n"
	edit := LibraryMemoryFields{Title: legacy, Markdown: "正文"}
	if _, err := editLibraryMemory(raw, name, edit, false); err != nil {
		t.Fatalf("cannot edit existing Markdown: %v", err)
	}
	edit.Title += "新"
	if _, err := editLibraryMemory(raw, name, edit, false); !errors.Is(err, fs.ErrInvalid) {
		t.Fatalf("accepted edited title outside the search range: %v", err)
	}
	edit.Title = strings.Repeat("新", documentTitleLimit)
	body, err := editLibraryMemory("", name, edit, true)
	if err != nil {
		t.Fatal(err)
	}
	concept, title, _, _ := documentMetadata(string(body))
	if title != edit.Title || concept != "memory" {
		t.Fatalf("new memory metadata: title=%q, type=%q", title, concept)
	}
}

func TestLibraryMemorySaveUpdatesBothIndexes(t *testing.T) {
	ctx := t.Context()
	store, _ := testLibrary(t, 0)
	folder, err := store.CreateLibraryNode(ctx, "one", "folder", "Projects", "root")
	if err != nil {
		t.Fatal(err)
	}
	created, err := store.CreateLibraryMemory(ctx, "one", folder.ID, LibraryMemoryFields{
		Title: "First", Description: "Olddescription", Tags: []string{"oldtag"}, Markdown: "oldbody",
	})
	if err != nil || created.Entry.ParentID != folder.ID || created.Entry.Kind != "memory" || created.Revision == "" {
		t.Fatalf("create memory: %+v, %v", created, err)
	}
	if _, err := store.GetLibraryMemory(ctx, "two", created.Entry.ID); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("another account can read memory: %v", err)
	}
	index := store.Scope(Space)
	if err := index.WriteIfMatch(ctx, "one", created.Entry.Path, []byte("---\ntype: memory\ntitle: First\n---\nagent edit"), 0600, false, created.Revision); err != nil {
		t.Fatal(err)
	}
	if _, err := store.SaveLibraryMemory(ctx, "one", created.Entry.ID, created.Revision, created.LibraryMemoryFields); !errors.Is(err, ErrVersionConflict) {
		t.Fatalf("expected stale revision to fail after Agent edit: %v", err)
	}
	current, err := store.GetLibraryMemory(ctx, "one", created.Entry.ID)
	if err != nil || current.Markdown != "agent edit" {
		t.Fatalf("agent edit lost: %+v, %v", current, err)
	}
	updated, err := store.SaveLibraryMemory(ctx, "one", created.Entry.ID, current.Revision, LibraryMemoryFields{
		Title: "Newtitle", Description: "Newdescription", Tags: []string{"newtag"}, Markdown: "newbody",
	})
	if err != nil || updated.Entry.ID != created.Entry.ID || updated.Entry.Path != "/Projects/Newtitle.md" || updated.Revision == current.Revision {
		t.Fatalf("update memory: %+v, %v", updated, err)
	}
	for term, want := range map[string]int{
		"Newtitle": 1, "Newdescription": 1, "newtag": 1, "newbody": 0,
		"Olddescription": 0, "oldtag": 0, "oldbody": 0,
	} {
		indexHits, err := store.SearchNodes(ctx, "one", []SearchRoot{{Account: "one", Scope: Space, Path: "/", Virtual: "/mnt", Type: "memory"}}, term, "", 10)
		if err != nil || len(indexHits.Hits) != want {
			t.Fatalf("index search %q, want %d: %+v, %v", term, want, indexHits, err)
		}
		libraryHits, err := store.LibraryList(ctx, "one", LibraryFilter{Category: "memory", Query: term})
		if err != nil || len(libraryHits.Entries) != want {
			t.Fatalf("library search %q, want %d: %+v, %v", term, want, libraryHits, err)
		}
	}
}
