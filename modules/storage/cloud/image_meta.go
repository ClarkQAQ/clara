package blob

import (
	"context"
	"encoding/json"
	"image"
	"io"

	storedblob "clara/ent/cloud/blob"
	imagefile "clara/pkg/tool/fs/image"
)

type imageInfo struct {
	BlurHash string         `json:"blurhash,omitempty"`
	Format   string         `json:"format"`
	Width    int            `json:"width"`
	Height   int            `json:"height"`
	Exif     map[string]any `json:"exif,omitempty"`
}

// ImagePreview contains only the placeholder and display dimensions, without EXIF.
type ImagePreview struct {
	BlurHash    string `json:"blurhash,omitempty"`
	ImageWidth  int    `json:"imageWidth,omitempty"`
	ImageHeight int    `json:"imageHeight,omitempty"`
}

func imagePreview(raw json.RawMessage) ImagePreview {
	var meta struct {
		BlurHash      string
		Width, Height int
		Exif          struct{ Orientation int }
	}
	if len(raw) == 0 || json.Unmarshal(raw, &meta) != nil || meta.BlurHash == "" {
		return ImagePreview{}
	}
	if meta.Exif.Orientation >= 5 && meta.Exif.Orientation <= 8 {
		meta.Width, meta.Height = meta.Height, meta.Width
	}
	return ImagePreview{BlurHash: meta.BlurHash, ImageWidth: meta.Width, ImageHeight: meta.Height}
}

// Decode new uploads before taking the installation write lock. The upsert keeps
// the original metadata if another writer publishes the same digest first.
func (s *storage) prepareImage(ctx context.Context, source *contentSource) {
	if source.kind != "image" {
		return
	}
	if exists, err := s.db.Blob.Query().Where(storedblob.IDEQ(source.SHA512)).Exist(ctx); err == nil && exists {
		return
	}
	source.imageMeta = s.readImageInfo(ctx, *source)
}

func (info imageInfo) orientation() int {
	switch value := info.Exif["Orientation"].(type) {
	case uint16:
		return int(value)
	case uint32:
		return int(value)
	case float64:
		return int(value)
	}
	return 0
}

func (s *storage) readImageInfo(ctx context.Context, source contentSource) json.RawMessage {
	if source.open == nil || ctx.Err() != nil {
		return nil
	}
	reader, err := source.open()
	if err != nil {
		return nil
	}
	defer reader.Close()
	input := struct {
		io.Reader
		io.Seeker
	}{contextReader{ctx, reader}, reader}
	cfg, format, err := image.DecodeConfig(input)
	if err != nil || cfg.Width < 1 || cfg.Height < 1 {
		return json.RawMessage{}
	}
	info := imageInfo{Format: format, Width: cfg.Width, Height: cfg.Height}
	if data, ok := reader.(io.ReaderAt); ok {
		info.Exif = imagefile.ReadEXIF(data, source.Size, format)
	}
	limits := s.values().Limits()
	if source.Size <= limits.ImageBytes && cfg.Width <= limits.ImagePixels/cfg.Height {
		if _, err := reader.Seek(0, io.SeekStart); err == nil {
			if frame, err := imagefile.DecodeFrame(input, int64(limits.ImagePixels)); err == nil {
				info.BlurHash = imagefile.BlurHash(frame, info.orientation())
			}
		}
	}
	raw, _ := json.Marshal(info)
	return raw
}
