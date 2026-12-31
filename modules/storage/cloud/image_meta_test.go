package blob

import (
	"archive/zip"
	"bytes"
	"image"
	"image/jpeg"
	"image/png"
	"testing"
)

func TestImageMetadataIngestion(t *testing.T) {
	s, db := testLibrary(t, 0)
	ctx := t.Context()
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	var raw bytes.Buffer
	img := image.NewRGBA(image.Rect(0, 0, 7, 13))
	check(jpeg.Encode(&raw, img, nil))
	jpegBody := raw.Bytes()
	segment := []byte("\xff\xe1\x00\x22Exif\x00\x00II*\x00\x08\x00\x00\x00\x01\x00\x12\x01\x03\x00\x01\x00\x00\x00\x06\x00\x00\x00\x00\x00\x00\x00")
	body := bytes.Join([][]byte{jpegBody[:2], segment, jpegBody[2:]}, nil)
	check(s.Write(ctx, "one", "/plain", body, 0600, false, false))
	_, err := s.WriteStream(ctx, "one", "/copy.jpg", bytes.NewReader(body), 0600, false, false, "")
	check(err)
	if db.Blob.Query().CountX(ctx) != 1 {
		t.Fatal("duplicate image stored")
	}
	for _, name := range []string{"/plain", "/copy.jpg"} {
		entry, err := s.Stat(ctx, "one", name)
		check(err)
		data, ok := entry.Meta["image"].(imageInfo)
		if !ok || data.Width != 7 || data.Height != 13 || data.Exif["Orientation"] != float64(6) || data.Format != "jpeg" || data.BlurHash == "" {
			t.Fatalf("%s metadata %+v", name, entry.Meta)
		}
	}
	copyEntry, err := s.Stat(ctx, "one", "/copy.jpg")
	check(err)
	item, err := s.LibraryEntry(ctx, "one", copyEntry.ID)
	check(err)
	if item.ImageWidth != 13 || item.ImageHeight != 7 || item.BlurHash == "" {
		t.Fatalf("preview ignored orientation: %+v", item.ImagePreview)
	}
	thumb, err := s.GridThumbnail(ctx, "one", copyEntry.ID, "")
	check(err)
	cfg, err := jpeg.DecodeConfig(bytes.NewReader(thumb.Data))
	check(err)
	if cfg.Width != 13 || cfg.Height != 7 {
		t.Fatalf("orientation was lost in the thumbnail: %+v", cfg)
	}
	body[12] = 0
	check(s.Write(ctx, "one", "/broken.jpg", body, 0600, false, false))
	entry, err := s.Stat(ctx, "one", "/broken.jpg")
	check(err)
	if data, ok := entry.Meta["image"].(imageInfo); !ok || data.Height != 13 || len(data.Exif) != 0 {
		t.Fatalf("invalid EXIF affected dimensions %+v", entry.Meta)
	}
	var archive bytes.Buffer
	w := zip.NewWriter(&archive)
	f, err := w.Create("import.png")
	check(err)
	check(png.Encode(f, img))
	check(w.Close())
	check(s.runArchive(ctx, queueZip(t, s, archive.Bytes())))
	entry, err = s.Stat(ctx, "one", "/import.png")
	check(err)
	if data, ok := entry.Meta["image"].(imageInfo); !ok || data.Height != 13 || data.Width != 7 || data.Format != "png" || data.BlurHash == "" {
		t.Fatalf("archive lost metadata %+v", entry.Meta)
	}
}
