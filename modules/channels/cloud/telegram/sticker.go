package telegram

import (
	"context"
	"errors"
	"net/http"

	"clara/internal/selected/channels/cloud/wire"
	"github.com/gotd/td/tg"
)

func locateSticker(media tg.MessageMediaClass) (*tg.Document, *tg.DocumentAttributeSticker) {
	item, ok := media.(*tg.MessageMediaDocument)
	if !ok {
		return nil, nil
	}
	doc, ok := item.Document.(*tg.Document)
	if !ok {
		return nil, nil
	}
	for _, attribute := range doc.Attributes {
		if sticker, ok := attribute.(*tg.DocumentAttributeSticker); ok {
			return doc, sticker
		}
	}
	return nil, nil
}

func (c *connection) stickerCollector(doc *tg.Document) func(context.Context) ([]wire.File, error) {
	location := &tg.InputDocumentFileLocation{ID: doc.ID, AccessHash: doc.AccessHash, FileReference: doc.FileReference}
	file := attachment{location: location, dc: doc.DCID}
	switch doc.MimeType {
	case "image/webp":
		file.size = doc.Size
		file.file = wire.File{Name: "sticker.webp", Mime: doc.MimeType}
		return c.collectAttachment(file)
	case "application/x-tgsticker", "video/webm":
		preview := largestStickerPreview(doc.Thumbs)
		if preview.size == 0 {
			return nil
		}
		location.ThumbSize = preview.kind
		file.size = preview.size
		return func(ctx context.Context) ([]wire.File, error) {
			if limit := c.options.maxUploadBytes(); preview.size > limit {
				return nil, &wire.FileSizeError{Limit: limit}
			}
			body := preview.body
			if body == nil {
				var err error
				body, err = c.downloadAttachment(ctx, file)
				if err != nil {
					return nil, err
				}
			}
			return stickerPreviewFile(body)
		}
	default:
		return nil
	}
}

func stickerPreviewFile(body []byte) ([]wire.File, error) {
	mime := http.DetectContentType(body)
	var name string
	switch mime {
	case "image/webp":
		name = "sticker-preview.webp"
	case "image/jpeg":
		name = "sticker-preview.jpg"
	default:
		return nil, errors.New("Telegram sticker preview is not a supported image")
	}
	return []wire.File{{Name: name, Mime: mime, Body: body}}, nil
}

type stickerPreview struct {
	kind string
	size int64
	body []byte
}

func largestStickerPreview(thumbs []tg.PhotoSizeClass) (best stickerPreview) {
	var largest int64
	for _, thumb := range thumbs {
		var preview stickerPreview
		var width, height int
		switch thumb := thumb.(type) {
		case *tg.PhotoSize:
			preview = stickerPreview{kind: thumb.Type, size: int64(thumb.Size)}
			width, height = thumb.W, thumb.H
		case *tg.PhotoSizeProgressive:
			if len(thumb.Sizes) == 0 {
				continue
			}
			preview = stickerPreview{kind: thumb.Type, size: int64(thumb.Sizes[len(thumb.Sizes)-1])}
			width, height = thumb.W, thumb.H
		case *tg.PhotoCachedSize:
			preview = stickerPreview{size: int64(len(thumb.Bytes)), body: thumb.Bytes}
			width, height = thumb.W, thumb.H
		default:
			continue
		}
		if width < 1 || height < 1 || preview.size < 1 || (preview.kind == "" && preview.body == nil) {
			continue
		}
		if pixels := int64(width) * int64(height); pixels > largest {
			largest, best = pixels, preview
		}
	}
	return best
}
