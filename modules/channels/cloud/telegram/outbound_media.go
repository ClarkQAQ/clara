package telegram

import (
	"bytes"
	"context"
	"encoding/binary"
	"fmt"
	"image"
	_ "image/jpeg"
	"image/png"
	"math"
	"path"
	"strings"
	"time"

	"clara/internal/selected/channels/cloud/wire"
	"github.com/HugoSmits86/nativewebp"
	"golang.org/x/image/draw"
)

const (
	maxTelegramPhoto    = 10 << 20
	maxTelegramSticker  = 512 << 10
	telegramStickerSide = 512
)

func prepareMedia(ctx context.Context, file wire.File, imagePixels int) (wire.File, error) {
	if err := ctx.Err(); err != nil {
		return wire.File{}, err
	}
	var ready wire.File
	var err error
	switch file.Type {
	case "", wire.AttachmentFile:
		return file, nil
	case wire.AttachmentImage, wire.AttachmentSticker:
		ready, err = prepareImage(file, imagePixels)
	case wire.AttachmentVoice:
		ready, err = prepareVoice(ctx, file)
	case wire.AttachmentAudio:
		ready, err = prepareAudio(ctx, file)
	case wire.AttachmentVideo:
		ready, err = prepareVideo(ctx, file)
	default:
		err = fmt.Errorf("unsupported Telegram attachment type %q", file.Type)
	}
	if ctx.Err() != nil {
		return wire.File{}, ctx.Err()
	}
	if err != nil {
		return wire.File{}, fmt.Errorf("%w: %s", wire.ErrAttachmentUnavailable, err)
	}
	return ready, nil
}

func prepareImage(file wire.File, imagePixels int) (wire.File, error) {
	config, format, err := image.DecodeConfig(bytes.NewReader(file.Body))
	if err != nil || (format != "jpeg" && format != "png" && format != "webp") ||
		config.Width <= 0 || config.Height <= 0 || config.Width > imagePixels/config.Height || animatedImage(format, file.Body) {
		return wire.File{}, fmt.Errorf("Telegram %s requires a valid static JPEG, PNG, or WebP", file.Type)
	}
	pixels, _, err := image.Decode(bytes.NewReader(file.Body))
	if err != nil || pixels.Bounds().Dx() != config.Width || pixels.Bounds().Dy() != config.Height {
		return wire.File{}, fmt.Errorf("invalid Telegram image")
	}
	width, height := config.Width, config.Height
	if file.Type == wire.AttachmentSticker {
		if longest := max(width, height); longest != telegramStickerSide {
			width = max(1, (width*telegramStickerSide+longest/2)/longest)
			height = max(1, (height*telegramStickerSide+longest/2)/longest)
			resized := image.NewNRGBA(image.Rect(0, 0, width, height))
			draw.CatmullRom.Scale(resized, resized.Bounds(), pixels, pixels.Bounds(), draw.Src, nil)
			pixels = resized
		}
		if format != "webp" || width != config.Width || height != config.Height || len(file.Body) > maxTelegramSticker {
			var encoded bytes.Buffer
			if err := nativewebp.Encode(&encoded, pixels, &nativewebp.Options{CompressionLevel: nativewebp.BestCompression}); err != nil {
				return wire.File{}, fmt.Errorf("could not encode Telegram WebP sticker: %w", err)
			}
			file.Body = encoded.Bytes()
		}
		if len(file.Body) > maxTelegramSticker {
			return wire.File{}, fmt.Errorf("Telegram WebP sticker exceeds 512 KiB")
		}
		file.Name, file.Mime = mediaFilename(file.Name, ".webp"), "image/webp"
	} else {
		short, long := min(width, height), max(width, height)
		if width+height > 10_000 || long > short*20 {
			return wire.File{}, fmt.Errorf("Telegram photo dimensions are out of range")
		}
		if format == "webp" {
			var encoded bytes.Buffer
			if err := png.Encode(&encoded, pixels); err != nil {
				return wire.File{}, fmt.Errorf("could not encode Telegram PNG photo: %w", err)
			}
			file.Body, format = encoded.Bytes(), "png"
		}
		if len(file.Body) > maxTelegramPhoto {
			return wire.File{}, fmt.Errorf("Telegram photo exceeds 10 MiB")
		}
		file.Name, file.Mime = mediaFilename(file.Name, ".png"), "image/png"
		if format == "jpeg" {
			file.Name, file.Mime = mediaFilename(file.Name, ".jpg"), "image/jpeg"
		}
	}
	file.Media = &wire.FileMedia{Width: width, Height: height}
	return file, nil
}

func animatedImage(format string, body []byte) bool {
	if format == "webp" {
		return len(body) >= 21 && string(body[12:16]) == "VP8X" && body[20]&0x02 != 0
	}
	if format != "png" {
		return false
	}
	for pos := 8; len(body)-pos >= 12; {
		size := int(binary.BigEndian.Uint32(body[pos:]))
		switch string(body[pos+4 : pos+8]) {
		case "acTL":
			return true
		case "IDAT":
			return false
		}
		if size < 0 || size > len(body)-pos-12 {
			break
		}
		pos += size + 12
	}
	return false
}

func mediaFilename(name, extension string) string {
	base := strings.TrimSuffix(name, path.Ext(name))
	if base == "" {
		base = "attachment"
	}
	return base + extension
}

func mediaDuration(samples, rate uint64) time.Duration {
	if rate == 0 || samples > math.MaxInt32*rate {
		return 0
	}
	return time.Duration(samples/rate)*time.Second + time.Duration(samples%rate)*time.Second/time.Duration(rate)
}
