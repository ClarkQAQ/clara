package blob

import (
	"bytes"
	"errors"
	"image"
	"image/png"
	"io/fs"
	"path"
	"testing"
)

func TestImageSearchSymbols(t *testing.T) {
	store, _ := testLibrary(t, 0)
	ctx := t.Context()
	images := store.Scope(Space)
	for _, name := range []string{"hands", "👋 reactions"} {
		if _, err := store.CreateLibraryNode(ctx, "one", "folder", name, "root"); err != nil {
			t.Fatal(err)
		}
	}
	var icon bytes.Buffer
	if err := png.Encode(&icon, image.NewRGBA(image.Rect(0, 0, 1, 1))); err != nil {
		t.Fatal(err)
	}
	for _, file := range []string{"/hands/👋.png", "/hands/plain.png", "/hands/👋/path.png", "/hands/nope.png"} {
		if err := images.Mkdir(ctx, "one", path.Dir(file), 0755, true); err != nil && !errors.Is(err, fs.ErrExist) {
			t.Fatal(err)
		}
		if err := images.Write(ctx, "one", file, icon.Bytes(), 0600, false, false); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := images.PatchMeta(ctx, "one", "/hands/plain.png", map[string]any{
		"tags": []string{"wave 👋", "✌️"},
	}, 0); err != nil {
		t.Fatal(err)
	}
	search := func(kind, query, cursor string) SearchPage {
		t.Helper()
		root := SearchRoot{Account: "one", Scope: Space, Path: "/", Virtual: "/", Type: kind}
		page, err := store.SearchNodes(ctx, "one", []SearchRoot{root}, query, cursor, 1)
		if err != nil {
			t.Fatal(err)
		}
		return page
	}
	var cursor string
	for _, file := range []string{"/hands/👋.png", "/hands/plain.png", "/hands/👋/path.png"} {
		page := search("image", "👋", cursor)
		if len(page.Hits) != 1 || page.Hits[0].Path != file {
			t.Fatalf("symbol page for %q: %+v", file, page)
		}
		cursor = page.NextCursor
	}
	if cursor != "" {
		t.Fatalf("unexpected next page: %s", cursor)
	}
	if page := search("image", "✌️", ""); len(page.Hits) != 1 || page.Hits[0].Path != "/hands/plain.png" {
		t.Fatalf("symbol search with variation selector: %+v", page)
	}
	if page := search("", "👋", ""); len(page.Hits) != 1 {
		t.Fatalf("unfiltered emoji search failed: %+v", page)
	}
}
