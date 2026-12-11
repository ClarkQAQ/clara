package blob

import (
	"bytes"
	"image"
	"image/png"
	"testing"
)

func TestStickerSearchSymbols(t *testing.T) {
	store, _ := testLibrary(t, 0)
	ctx := t.Context()
	stickers := store.Scope(StickerPacks)
	for _, name := range []string{"hands", "👋 reactions"} {
		if _, err := store.CreatePack(ctx, "one", StickerPacks, name); err != nil {
			t.Fatal(err)
		}
	}
	var icon bytes.Buffer
	if err := png.Encode(&icon, image.NewRGBA(image.Rect(0, 0, 1, 1))); err != nil {
		t.Fatal(err)
	}
	for _, file := range []string{"/hands/👋.png", "/hands/plain.png", "/hands/👋/path.png", "/hands/nope.png"} {
		if err := stickers.Write(ctx, "one", file, icon.Bytes(), 0600, true, false); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := stickers.PatchMeta(ctx, "one", "/hands/plain.png", map[string]any{
		"tags": []string{"wave 👋", "✌️"},
	}, 0); err != nil {
		t.Fatal(err)
	}
	search := func(kind, query, cursor string) SearchPage {
		t.Helper()
		root := SearchRoot{Account: "one", Scope: StickerPacks, Path: "/", Virtual: "/", Kind: kind}
		page, err := store.SearchNodes(ctx, "one", []SearchRoot{root}, query, cursor, 1)
		if err != nil {
			t.Fatal(err)
		}
		return page
	}
	var cursor string
	for _, file := range []string{"/hands/👋.png", "/hands/plain.png", "/hands/👋/path.png"} {
		page := search("sticker", "👋", cursor)
		if len(page.Hits) != 1 || page.Hits[0].Path != file {
			t.Fatalf("symbol page for %q: %+v", file, page)
		}
		cursor = page.NextCursor
	}
	if cursor != "" {
		t.Fatalf("unexpected next page: %s", cursor)
	}
	if page := search("sticker_pack", "👋", ""); len(page.Hits) != 1 || page.Hits[0].Path != "/👋 reactions" {
		t.Fatalf("symbol search for pack: %+v", page)
	}
	if page := search("sticker", "✌️", ""); len(page.Hits) != 1 || page.Hits[0].Path != "/hands/plain.png" {
		t.Fatalf("symbol search with variation selector: %+v", page)
	}
	if page := search("", "👋", ""); len(page.Hits) != 0 {
		t.Fatalf("unfiltered search changed: %+v", page)
	}
}
