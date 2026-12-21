package blob

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"image"
	"io"
	"strings"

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
		if tags := exifBlock(io.NewSectionReader(data, 0, source.Size), format); tags != nil {
			info.Exif = exifFields(tags)
		}
	}
	limits := s.values().Limits()
	if source.Size <= limits.ImageBytes && cfg.Width <= limits.ImagePixels/cfg.Height {
		if _, err := reader.Seek(0, io.SeekStart); err == nil {
			if frame, err := imagefile.DecodeFrame(input, int64(limits.ImagePixels)); err == nil {
				info.BlurHash = blurHash(frame, info.orientation())
			}
		}
	}
	raw, _ := json.Marshal(info)
	return raw
}

// Traverse image containers by offset, skipping pixels and unrelated chunks.
func exifBlock(r *io.SectionReader, format string) *io.SectionReader {
	var offset int64
	switch format {
	case "tiff":
		return r
	case "jpeg":
		offset = 2
	case "webp":
		offset = 12
	case "png":
		offset = 8
	default:
		return nil
	}
	var head [10]byte
	for offset < r.Size() {
		if _, err := r.ReadAt(head[:], offset); err != nil {
			return nil
		}
		switch format {
		case "jpeg":
			if head[0] != 0xff || head[1] == 0xda || head[1] == 0xd9 {
				return nil
			}
			if head[1] == 0xff {
				offset++
				continue
			}
			n := int64(binary.BigEndian.Uint16(head[2:4])) + 2
			if n < 4 || offset+n > r.Size() {
				return nil
			}
			if head[1] == 0xe1 && n >= 10 && string(head[4:]) == "Exif\x00\x00" {
				return io.NewSectionReader(r, offset+10, n-10)
			}
			offset += n
		case "png":
			n := int64(binary.BigEndian.Uint32(head[:4]))
			if offset+n+12 > r.Size() {
				return nil
			}
			if string(head[4:8]) == "eXIf" {
				return io.NewSectionReader(r, offset+8, n)
			}
			offset += n + 12
		case "webp":
			n := int64(binary.LittleEndian.Uint32(head[4:8]))
			if offset+n+8 > r.Size() {
				return nil
			}
			if string(head[:4]) == "EXIF" {
				start := offset + 8
				var magic [6]byte
				if n >= 6 {
					_, _ = r.ReadAt(magic[:], start)
					if string(magic[:]) == "Exif\x00\x00" {
						start += 6
						n -= 6
					}
				}
				return io.NewSectionReader(r, start, n)
			}
			offset += n + 8 + n%2
		}
	}
	return nil
}

var exifNames = map[uint16]string{
	0x010e: "ImageDescription", 0x010f: "Make", 0x0110: "Model", 0x0112: "Orientation",
	0x011a: "XResolution", 0x011b: "YResolution", 0x0128: "ResolutionUnit", 0x0131: "Software",
	0x0132: "DateTime", 0x013b: "Artist", 0x8298: "Copyright", 0x829a: "ExposureTime",
	0x829d: "FNumber", 0x8827: "ISOSpeedRatings", 0x9003: "DateTimeOriginal", 0x9004: "DateTimeDigitized",
	0x9011: "OffsetTimeOriginal", 0x9207: "MeteringMode", 0x9209: "Flash", 0x920a: "FocalLength",
	0xa001: "ColorSpace", 0xa403: "WhiteBalance", 0xa405: "FocalLengthIn35mmFilm", 0xa434: "LensModel",
}

// Decode the primary and camera IFDs, excluding thumbnails and private maker data.
func exifFields(r *io.SectionReader) map[string]any {
	var head [8]byte
	if _, err := r.ReadAt(head[:], 0); err != nil {
		return nil
	}
	var order binary.ByteOrder
	switch string(head[:4]) {
	case "II*\x00":
		order = binary.LittleEndian
	case "MM\x00*":
		order = binary.BigEndian
	default:
		return nil
	}
	values := map[string]any{}
	offsets := []uint32{order.Uint32(head[4:])}
	for i := 0; i < len(offsets); i++ {
		base := int64(offsets[i])
		if _, err := r.ReadAt(head[:2], base); err != nil {
			continue
		}
		var tag [12]byte
		for j := range int64(order.Uint16(head[:2])) {
			if _, err := r.ReadAt(tag[:], base+2+j*12); err != nil {
				break
			}
			code, typ := order.Uint16(tag[:]), order.Uint16(tag[2:])
			count, pos := int64(order.Uint32(tag[4:])), order.Uint32(tag[8:])
			if code == 0x8769 && typ == 4 && count == 1 && len(offsets) == 1 {
				offsets = append(offsets, pos)
			}
			name := exifNames[code]
			if name == "" || count == 0 {
				continue
			}
			switch {
			case typ == 2:
				data := tag[8:]
				if count > 4 {
					if int64(pos)+count > r.Size() {
						continue
					}
					data = make([]byte, count)
					if _, err := r.ReadAt(data, int64(pos)); err != nil {
						continue
					}
				}
				value := strings.TrimSpace(strings.TrimRight(string(data[:count]), "\x00"))
				if value != "" {
					values[name] = value
				}
			case typ == 3 && count == 1:
				values[name] = order.Uint16(tag[8:])
			case typ == 4 && count == 1:
				values[name] = pos
			case typ == 5 && count == 1:
				var frac [8]byte
				if _, err := r.ReadAt(frac[:], int64(pos)); err != nil {
					continue
				}
				if den := order.Uint32(frac[4:]); den != 0 {
					values[name] = float64(order.Uint32(frac[:])) / float64(den)
				}
			}
		}
	}
	return values
}
