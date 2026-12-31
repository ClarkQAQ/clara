package telegram

import (
	"bytes"
	"context"
	"errors"
	"io"

	"clara/internal/selected/channels/cloud/wire"
	"clara/pkg/util/transferidle"
	gotd "github.com/gotd/td/telegram"
	"github.com/gotd/td/tg"
)

type downloadFunc func(context.Context, int, tg.InputFileLocationClass, io.Writer) error

func downloadWith(client *gotd.Client) downloadFunc {
	return func(ctx context.Context, dc int, location tg.InputFileLocationClass, writer io.Writer) error {
		if dc == 0 || dc == client.Config().ThisDC {
			_, err := client.Download(location).Stream(ctx, writer)
			return err
		}
		pool, err := client.DC(ctx, dc, 1)
		if err != nil {
			return err
		}
		defer pool.Close()
		_, err = client.Downloader().Download(tg.NewClient(pool), location).Stream(ctx, writer)
		return err
	}
}

type attachment struct {
	location tg.InputFileLocationClass
	dc       int
	size     int64
	file     wire.File
}

func (c *connection) mediaCollector(media tg.MessageMediaClass) func(context.Context) ([]wire.File, error) {
	file, ok := locateAttachment(media)
	if !ok {
		return nil
	}
	return c.collectAttachment(file)
}

func (c *connection) collectAttachment(file attachment) func(context.Context) ([]wire.File, error) {
	return func(ctx context.Context) ([]wire.File, error) {
		body, err := c.downloadAttachment(ctx, file)
		if err != nil {
			return nil, err
		}
		result := file.file
		result.Body = body
		return []wire.File{result}, nil
	}
}

func (c *connection) downloadAttachment(ctx context.Context, file attachment) ([]byte, error) {
	limit := c.options.maxUploadBytes()
	if file.size > limit {
		return nil, &wire.FileSizeError{Limit: limit}
	}
	ctx, idle := transferidle.Start(ctx, transferidle.Timeout(ctx, c.options.limits().HTTPTimeout))
	defer idle.Stop()
	buffer := &limitedDownload{limit: limit}
	c.active.Add(1)
	defer c.active.Add(-1)
	err := c.download(transferidle.WithOwner(ctx), file.dc, file.location, idle.Writer(buffer))
	if cause := context.Cause(ctx); cause != nil {
		return nil, cause
	}
	if err != nil {
		var oversized *wire.FileSizeError
		if errors.As(err, &oversized) || sessionLost(err) {
			return nil, err
		}
		return nil, errors.New("Telegram file could not be fetched")
	}
	return buffer.Bytes(), nil
}

type limitedDownload struct {
	bytes.Buffer
	limit int64
}

func (w *limitedDownload) Write(data []byte) (int, error) {
	if int64(len(data)) > w.limit-int64(w.Len()) {
		return 0, &wire.FileSizeError{Limit: w.limit}
	}
	return w.Buffer.Write(data)
}

func locateAttachment(media tg.MessageMediaClass) (attachment, bool) {
	switch media := media.(type) {
	case *tg.MessageMediaDocument:
		doc, ok := media.Document.(*tg.Document)
		if !ok || media.Round || media.Voice || media.Video {
			return attachment{}, false
		}
		name := "file"
		for _, attribute := range doc.Attributes {
			switch attribute := attribute.(type) {
			case *tg.DocumentAttributeFilename:
				if attribute.FileName != "" {
					name = attribute.FileName
				}
			case *tg.DocumentAttributeAnimated, *tg.DocumentAttributeAudio, *tg.DocumentAttributeCustomEmoji,
				*tg.DocumentAttributeSticker, *tg.DocumentAttributeVideo:
				return attachment{}, false
			}
		}
		return attachment{
			location: &tg.InputDocumentFileLocation{ID: doc.ID, AccessHash: doc.AccessHash, FileReference: doc.FileReference},
			dc:       doc.DCID,
			size:     doc.Size,
			file:     wire.File{Name: name, Mime: doc.MimeType},
		}, true
	case *tg.MessageMediaPhoto:
		photo, ok := media.Photo.(*tg.Photo)
		if !ok {
			return attachment{}, false
		}
		kind, length := largestPhotoSize(photo.Sizes)
		if kind == "" {
			return attachment{}, false
		}
		return attachment{
			location: &tg.InputPhotoFileLocation{ID: photo.ID, AccessHash: photo.AccessHash, FileReference: photo.FileReference, ThumbSize: kind},
			dc:       photo.DCID,
			size:     length,
			file:     wire.File{Name: "photo.jpg", Mime: "image/jpeg"},
		}, true
	default:
		return attachment{}, false
	}
}

func largestPhotoSize(sizes []tg.PhotoSizeClass) (kind string, length int64) {
	var area int64
	for _, size := range sizes {
		switch size := size.(type) {
		case *tg.PhotoSize:
			if pixels := int64(size.W) * int64(size.H); pixels > area {
				area, kind, length = pixels, size.Type, int64(size.Size)
			}
		case *tg.PhotoSizeProgressive:
			if pixels := int64(size.W) * int64(size.H); pixels > area && len(size.Sizes) > 0 {
				area, kind, length = pixels, size.Type, int64(size.Sizes[len(size.Sizes)-1])
			}
		}
	}
	return kind, length
}
