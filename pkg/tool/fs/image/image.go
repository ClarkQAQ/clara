// Package image reads and normalizes static images for model inspection.
package image

import (
	"bufio"
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"image"
	"image/gif"
	"image/jpeg"
	"image/png"
	"io"
	"math"
	"net/http"
	"path"
	"strings"

	clarafs "clara/pkg/tool/fs"
	"clara/pkg/util/errs"
	_ "golang.org/x/image/bmp"
	"golang.org/x/image/draw"
	"golang.org/x/image/riff"
	_ "golang.org/x/image/tiff"
	_ "golang.org/x/image/webp"
)

const (
	DefaultMaxBytes     = 16 << 20
	DefaultMaxDimension = 2048
	DefaultMaxPixels    = 64_000_000
)

// Options bounds image decoding and output.
type Options struct {
	MaxBytes     int64
	MaxDimension int
	MaxPixels    int64 // Source pixel limit checked before decoding.
	// MaxOutputPixels bounds the area of the resized image. Zero leaves the area unrestricted.
	MaxOutputPixels int64
	// MaxEncodedBytes overrides the source byte limit when encoding the model copy.
	MaxEncodedBytes int64
	// FirstFrame permits a still preview of GIF, PNG and WebP animations.
	FirstFrame  bool
	Orientation int // EXIF orientation applied to the resized copy.
}

// View is one image normalized for a model.
type View struct {
	Path         clarafs.Path
	Data         []byte
	MIME         string
	SourceMIME   string
	Width        int
	Height       int
	SourceWidth  int
	SourceHeight int
	SourceSize   int64
}

// Dimensions reports the mapping from displayed pixels to the source file.
func (v View) Dimensions() string {
	size := fmt.Sprintf("%dx%d", v.Width, v.Height)
	if v.Width == v.SourceWidth && v.Height == v.SourceHeight {
		return size
	}
	return fmt.Sprintf("displayed %s, original %dx%d. Map to original pixels with x*%d/%d and y*%d/%d",
		size, v.SourceWidth, v.SourceHeight, v.SourceWidth, v.Width, v.SourceHeight, v.Height)
}

// Load reads one image from storage.
func Load(ctx context.Context, storage clarafs.FS, value clarafs.Path, options Options) (View, error) {
	options = withDefaults(options)
	entry, err := storage.Stat(ctx, value)
	if err != nil {
		return View{}, err
	}
	if entry.IsDir {
		return View{}, errs.New(errs.CodeInvalidArgument, "path is a directory")
	}
	if entry.Size > options.MaxBytes {
		return View{}, fmt.Errorf("image is larger than %d bytes", options.MaxBytes)
	}
	data, err := storage.ReadFile(ctx, value, options.MaxBytes+1)
	if err != nil {
		return View{}, err
	}
	normalized, err := Normalize(data, entry.Name, options)
	if err != nil {
		return View{}, err
	}
	normalized.Path = value
	normalized.SourceSize = entry.Size
	return normalized, nil
}

// Normalize decodes, validates, scales and re-encodes one image.
func Normalize(data []byte, filename string, options Options) (View, error) {
	options = withDefaults(options)
	if len(data) == 0 {
		return View{}, errors.New("image is empty")
	}
	if int64(len(data)) > options.MaxBytes {
		return View{}, fmt.Errorf("image is larger than %d bytes", options.MaxBytes)
	}
	mime := detectMIME(data, filename)
	if !strings.HasPrefix(mime, "image/") {
		return View{}, fmt.Errorf("file is not a supported image (%s)", mime)
	}
	if !options.FirstFrame && isAnimatedWebP(data) {
		return View{}, errors.New("animated WebP images are not supported")
	}
	if !options.FirstFrame && mime == "image/png" && bytes.Contains(data, []byte("acTL")) {
		return View{}, errors.New("animated PNG images are not supported")
	}
	source, err := DecodeFrame(bytes.NewReader(data), options.MaxPixels)
	if err != nil {
		return View{}, err
	}
	if !options.FirstFrame && mime == "image/gif" {
		frames, err := gif.DecodeAll(bytes.NewReader(data))
		if err != nil {
			return View{}, fmt.Errorf("decode GIF: %w", err)
		}
		if len(frames.Image) != 1 {
			return View{}, errors.New("animated GIF images are not supported")
		}
	}
	original := source.Bounds().Size()
	source = scale(source, options.MaxDimension, options.MaxOutputPixels)
	source = Orient(source, options.Orientation)
	if options.Orientation >= 5 && options.Orientation <= 8 {
		original.X, original.Y = original.Y, original.X
	}
	view, err := encode(source, imageHasAlpha(source), options.MaxEncodedBytes)
	if err != nil {
		return View{}, err
	}
	view.SourceMIME = mime
	view.SourceWidth, view.SourceHeight = original.X, original.Y
	return view, nil
}

// DecodeFrame checks the pixel budget before decoding a single still or animation frame.
func DecodeFrame(src io.ReadSeeker, maxPixels int64) (image.Image, error) {
	reader := bufio.NewReader(src)
	header, _ := reader.Peek(21)
	if isAnimatedWebP(header) {
		frame, err := firstWebPFrame(reader)
		if err != nil {
			return nil, err
		}
		src = bytes.NewReader(frame)
		reader.Reset(src)
	}
	config, _, err := image.DecodeConfig(reader)
	if err != nil {
		return nil, fmt.Errorf("decode image config: %w", err)
	}
	if config.Width <= 0 || config.Height <= 0 {
		return nil, errors.New("image has no pixels")
	}
	if int64(config.Width) > maxPixels/int64(config.Height) {
		return nil, fmt.Errorf("image exceeds the %d-pixel decoding limit", maxPixels)
	}
	if _, err := src.Seek(0, io.SeekStart); err != nil {
		return nil, err
	}
	source, _, err := image.Decode(src)
	if err != nil {
		return nil, fmt.Errorf("decode image: %w", err)
	}
	return source, nil
}

func withDefaults(options Options) Options {
	if options.MaxBytes <= 0 {
		options.MaxBytes = DefaultMaxBytes
	}
	if options.MaxEncodedBytes <= 0 {
		options.MaxEncodedBytes = options.MaxBytes
	}
	if options.MaxDimension <= 0 {
		options.MaxDimension = DefaultMaxDimension
	}
	if options.MaxPixels <= 0 {
		options.MaxPixels = DefaultMaxPixels
	}
	return options
}

// HasImageHeader identifies image content without relying on the file name.
func HasImageHeader(head []byte) bool {
	mime := detectMIME(head, "")
	// The HTTP sniffer matches any text beginning with BM. A bitmap header
	// also has zero bytes in its reserved fields.
	if mime == "image/bmp" {
		return bytes.IndexByte(head, 0) >= 0
	}
	return strings.HasPrefix(mime, "image/")
}

func detectMIME(data []byte, filename string) string {
	if bytes.HasPrefix(data, []byte("II*\x00")) || bytes.HasPrefix(data, []byte("MM\x00*")) {
		return "image/tiff"
	}
	mime, _, _ := strings.Cut(http.DetectContentType(data), ";")
	if strings.HasPrefix(mime, "image/") {
		return mime
	}
	switch strings.ToLower(path.Ext(filename)) {
	case ".png":
		return "image/png"
	case ".jpg", ".jpeg":
		return "image/jpeg"
	case ".gif":
		return "image/gif"
	case ".webp":
		return "image/webp"
	case ".bmp":
		return "image/bmp"
	case ".tif", ".tiff":
		return "image/tiff"
	default:
		return mime
	}
}

// An ANMF chunk contains one complete WebP frame following its 16-byte frame header.
func firstWebPFrame(src io.Reader) ([]byte, error) {
	_, chunks, err := riff.NewReader(src)
	if err != nil {
		return nil, err
	}
	for {
		id, size, chunk, err := chunks.Next()
		if err != nil {
			return nil, errors.New("invalid animated WebP frame")
		}
		if string(id[:]) != "ANMF" || size < 24 {
			continue
		}
		var header [20]byte
		if _, err := io.ReadFull(chunk, header[:]); err != nil {
			return nil, err
		}
		var frame bytes.Buffer
		frame.WriteString("RIFF0000WEBP")
		if string(header[16:]) == "ALPH" {
			frame.WriteString("VP8X\x0a\x00\x00\x00\x10\x00\x00\x00")
			frame.Write(header[6:12])
		}
		frame.Write(header[16:])
		if _, err := io.Copy(&frame, chunk); err != nil {
			return nil, err
		}
		binary.LittleEndian.PutUint32(frame.Bytes()[4:], uint32(frame.Len()-8))
		return frame.Bytes(), nil
	}
}

func isAnimatedWebP(data []byte) bool {
	return len(data) >= 21 && string(data[:4]) == "RIFF" && string(data[8:16]) == "WEBPVP8X" && data[20]&2 != 0
}

func scale(source image.Image, maxDimension int, maxPixels int64) image.Image {
	bounds := source.Bounds()
	width, height := bounds.Dx(), bounds.Dy()
	ratio := min(1, float64(maxDimension)/float64(max(width, height)))
	if maxPixels > 0 {
		ratio = min(ratio, math.Sqrt(float64(maxPixels)/(float64(width)*float64(height))))
	}
	if ratio >= 1 {
		return source
	}
	targetWidth := max(1, int(float64(width)*ratio))
	targetHeight := max(1, int(float64(height)*ratio))
	// A one-pixel short side can force a smaller long side for very narrow images.
	if maxPixels > 0 {
		if targetWidth >= targetHeight {
			targetWidth = int(min(int64(targetWidth), maxPixels/int64(targetHeight)))
		} else {
			targetHeight = int(min(int64(targetHeight), maxPixels/int64(targetWidth)))
		}
	}
	target := image.NewRGBA(image.Rect(0, 0, targetWidth, targetHeight))
	draw.CatmullRom.Scale(target, target.Bounds(), source, bounds, draw.Over, nil)
	return target
}

func imageHasAlpha(source image.Image) bool {
	bounds := source.Bounds()
	for y := bounds.Min.Y; y < bounds.Max.Y; y++ {
		for x := bounds.Min.X; x < bounds.Max.X; x++ {
			_, _, _, alpha := source.At(x, y).RGBA()
			if alpha != 0xffff {
				return true
			}
		}
	}
	return false
}

func encode(source image.Image, alpha bool, maxBytes int64) (View, error) {
	dimension := max(source.Bounds().Dx(), source.Bounds().Dy())
	current := source
	for {
		var buffer bytes.Buffer
		mime := "image/jpeg"
		var err error
		if alpha {
			mime = "image/png"
			err = png.Encode(&buffer, current)
		} else {
			err = jpeg.Encode(&buffer, current, &jpeg.Options{Quality: 85})
		}
		if err != nil {
			return View{}, err
		}
		if int64(buffer.Len()) <= maxBytes {
			size := current.Bounds().Size()
			return View{Data: buffer.Bytes(), MIME: mime, Width: size.X, Height: size.Y}, nil
		}
		if dimension <= 64 {
			return View{}, fmt.Errorf("image cannot fit within %d bytes", maxBytes)
		}
		dimension = int(float64(dimension) * 0.8)
		current = scale(current, dimension, 0)
	}
}

// Copy reads one image and writes the normalized bytes to target.
func Copy(ctx context.Context, storage clarafs.FS, source, target clarafs.Path, options Options) (View, error) {
	view, err := Load(ctx, storage, source, options)
	if err != nil {
		return View{}, err
	}
	if _, err := storage.WriteFile(ctx, target, view.Data, clarafs.WriteOptions{
		Mode: 0o644, CreateDirs: true, Overwrite: true,
	}); err != nil {
		return View{}, err
	}
	return view, nil
}

// DecodeAll is exposed for tests and document renderers.
func DecodeAll(data []byte) (image.Image, string, error) {
	reader := bytes.NewReader(data)
	source, format, err := image.Decode(reader)
	if err != nil {
		return nil, "", err
	}
	return source, format, nil
}

// Drain reads and closes an image body.
func Drain(body io.ReadCloser, limit int64) ([]byte, error) {
	defer body.Close()
	if limit <= 0 {
		limit = DefaultMaxBytes
	}
	data, err := io.ReadAll(io.LimitReader(body, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > limit {
		return nil, fmt.Errorf("image exceeds %d bytes", limit)
	}
	return data, nil
}

// Orient applies EXIF orientation to a scaled image.
func Orient(src image.Image, orientation int) image.Image {
	if orientation < 2 || orientation > 8 {
		return src
	}
	bounds := src.Bounds()
	w, h := bounds.Dx(), bounds.Dy()
	if orientation >= 5 {
		w, h = h, w
	}
	out := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := range h {
		for x := range w {
			u, v := x, y
			switch orientation {
			case 2, 3, 6, 7:
				u = w - 1 - x
			}
			switch orientation {
			case 3, 4, 7, 8:
				v = h - 1 - y
			}
			if orientation >= 5 {
				u, v = v, u
			}
			out.Set(x, y, src.At(bounds.Min.X+u, bounds.Min.Y+v))
		}
	}
	return out
}
