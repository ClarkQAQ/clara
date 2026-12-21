package blob

import (
	"bytes"
	"encoding/json"
	"image"
	"image/color"
	"image/gif"
	"image/png"
	"testing"

	"clara/internal/runtimesettings"
	"github.com/HugoSmits86/nativewebp"
)

// Reference vectors from the BlurHash TypeScript encoder for a 32px RGB ramp and its rotation.
func TestBlurHash(t *testing.T) {
	img := image.NewNRGBA(image.Rect(0, 0, 32, 32))
	for y := range 32 {
		for x := range 32 {
			img.SetNRGBA(x, y, color.NRGBA{R: uint8((31 - x) * 8), G: uint8(y * 8), B: 128, A: 255})
		}
	}
	for orientation, want := range map[int]string{
		1: "L*H2cX|_$5xGl}nkjtjHgJfjfQfj",
		6: "L*H2cXq8gco{|_odfjoK$5jtfQjt",
	} {
		if got := blurHash(img, orientation); got != want {
			t.Fatalf("orientation %d: %s, want %s", orientation, got, want)
		}
	}
	if got := blurHash(image.NewRGBA(image.Rect(0, 0, 1, 8)), 0); got != "L1Eyb[~qfQ~q~qoffQoffQfQfQfQ" {
		t.Fatalf("transparent pixels: %s", got)
	}
}

func TestBlurHashFirstFrame(t *testing.T) {
	s, _ := testLibrary(t, 0)
	ctx := t.Context()
	first := image.NewPaletted(image.Rect(0, 0, 40, 16), color.Palette{color.RGBA{R: 255, A: 255}})
	last := image.NewPaletted(first.Rect, color.Palette{color.Black})
	var g, w bytes.Buffer
	if err := gif.EncodeAll(&g, &gif.GIF{Image: []*image.Paletted{first, last}, Delay: []int{5, 5}}); err != nil {
		t.Fatal(err)
	}
	if err := nativewebp.EncodeAll(&w, &nativewebp.Animation{
		Images: []image.Image{first, last}, Durations: []uint{50, 50}, Disposals: []uint{0, 0},
	}, nil); err != nil {
		t.Fatal(err)
	}
	for name, data := range map[string]*bytes.Buffer{"test.gif": &g, "test.webp": &w} {
		file, _, err := s.CreateChatUpload(ctx, "one", name, name, data)
		if err != nil {
			t.Fatal(err)
		}
		content, err := s.ChatFileContent(ctx, "one", file.Path)
		if err != nil || content.BlurHash != "L9TI:j|cfQ|c|co1fQo1fQfQfQfQ" || content.ImageWidth != 40 || content.ImageHeight != 16 {
			t.Fatalf("%s first frame: %+v, %v", name, content.ImagePreview, err)
		}
	}
}

func TestBlurHashPixelBudgetAndLegacyContent(t *testing.T) {
	s, db := testLibrary(t, 0)
	ctx := t.Context()
	values := runtimesettings.Defaults()
	values.Overrides.ImagePixels = 64
	settings, err := runtimesettings.OpenWithDefaults(ctx, db, values)
	if err != nil {
		t.Fatal(err)
	}
	s.UseRuntimeSettings(settings)
	write := func(name string, data []byte) imageInfo {
		t.Helper()
		if _, err := s.WriteStream(ctx, "one", name, bytes.NewReader(data), 0600, false, true, ""); err != nil {
			t.Fatal(err)
		}
		entry, err := s.Stat(ctx, "one", name)
		if err != nil {
			t.Fatal(err)
		}
		info, ok := entry.Meta["image"].(imageInfo)
		if !ok {
			t.Fatalf("missing metadata for %s", name)
		}
		return info
	}
	var original []byte
	for _, width := range []int{63, 64, 65} {
		var buf bytes.Buffer
		if err := png.Encode(&buf, image.NewRGBA(image.Rect(0, 0, width, 1))); err != nil {
			t.Fatal(err)
		}
		info := write("/photo.png", buf.Bytes())
		if info.Width != width || (info.BlurHash != "") != (width <= 64) {
			t.Fatalf("pixel budget: %+v", info)
		}
		if width == 64 {
			original = buf.Bytes()
		}
	}
	if info := write("/broken.png", original[:33]); info.Width != 64 || info.BlurHash != "" {
		t.Fatalf("truncated image: %+v", info)
	}
	write("/photo.png", original)
	stored, err := s.DownloadMetadata(ctx, "one", "/photo.png")
	if err != nil {
		t.Fatal(err)
	}
	legacy := json.RawMessage(`{"format":"png","width":64,"height":1}`)
	if err := db.Blob.UpdateOneID(stored.Revision).SetImageMeta(legacy).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	if info := write("/copy.png", original); info.BlurHash != "" {
		t.Fatal("backfilled historic digest")
	}
	entry, err := s.LibraryEntry(ctx, "one", stored.ID)
	if err != nil || entry.ImagePreview != (ImagePreview{}) {
		t.Fatalf("legacy entry: %+v, %v", entry, err)
	}
	if _, err := s.GridThumbnail(ctx, "one", stored.ID, ""); err != nil {
		t.Fatal(err)
	}
	before := db.Blob.GetX(ctx, stored.Revision)
	if bytes.Contains(before.ImageMeta, []byte("blurhash")) {
		t.Fatal("thumbnail backfilled legacy metadata")
	}
}
