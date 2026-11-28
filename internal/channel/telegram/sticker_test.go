package telegram

import (
	"bytes"
	"context"
	"errors"
	"io"
	"testing"

	"github.com/gotd/td/tg"
)

func TestInboundTelegramSticker(t *testing.T) {
	webp := []byte("RIFF\x20\x00\x00\x00WEBPVP8L")
	jpeg := []byte("\xff\xd8\xff\xe0")
	for _, test := range []struct {
		name, mime, alt, text string
		thumbs                []tg.PhotoSizeClass
		download              bool
		failed                bool
		payload               []byte
		thumb, file, fileMIME string
	}{
		{
			name: "static original", mime: "image/webp", alt: "👋", text: "Telegram sticker 👋",
			download: true, payload: webp, file: "sticker.webp", fileMIME: "image/webp",
		},
		{
			name: "animated preview", mime: "application/x-tgsticker", alt: "😂", text: "Telegram sticker 😂",
			thumbs: []tg.PhotoSizeClass{
				&tg.PhotoSize{Type: "s", W: 60, H: 60, Size: 4},
				&tg.PhotoSizeProgressive{Type: "m", W: 150, H: 150, Sizes: []int{1, 4}},
			},
			download: true, payload: jpeg, thumb: "m", file: "sticker-preview.jpg", fileMIME: "image/jpeg",
		},
		{
			name: "video with cached preview", mime: "video/webm", text: "Telegram sticker",
			thumbs: []tg.PhotoSizeClass{
				&tg.PhotoSize{Type: "s", W: 100, H: 100, Size: 16},
				&tg.PhotoCachedSize{Type: "m", W: 300, H: 300, Bytes: webp},
			},
			payload: webp, file: "sticker-preview.webp", fileMIME: "image/webp",
		},
		{
			name: "no raster preview", mime: "application/x-tgsticker", alt: "👍", text: "Telegram sticker 👍",
			thumbs: []tg.PhotoSizeClass{&tg.PhotoPathSize{Type: "j", Bytes: []byte{1, 2}}},
		},
		{
			name: "download failed", mime: "image/webp", alt: "👋", text: "Telegram sticker 👋",
			download: true, failed: true,
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			var downloads int
			conn := &connection{
				context: t.Context(), self: &tg.User{ID: 2},
				download: func(_ context.Context, dc int, input tg.InputFileLocationClass, dst io.Writer) error {
					downloads++
					location := input.(*tg.InputDocumentFileLocation)
					if dc != 4 || location.ID != 42 || location.AccessHash != 5 || location.ThumbSize != test.thumb {
						t.Fatalf("unexpected download location: dc=%d %+v", dc, location)
					}
					if test.failed {
						return errors.New("fixture download error")
					}
					_, err := dst.Write(test.payload)
					return err
				},
			}
			inbound, err := conn.inbound(t.Context(), tg.Entities{Users: map[int64]*tg.User{1: {ID: 1}}}, &tg.Message{
				ID: 7, PeerID: &tg.PeerUser{UserID: 1},
				Media: &tg.MessageMediaDocument{Video: test.mime == "video/webm", Document: &tg.Document{
					ID: 42, AccessHash: 5, DCID: 4, Size: 16, MimeType: test.mime, Thumbs: test.thumbs,
					Attributes: []tg.DocumentAttributeClass{
						&tg.DocumentAttributeFilename{FileName: "generic-file"},
						&tg.DocumentAttributeSticker{Alt: test.alt},
					},
				}},
			})
			if err != nil || inbound.Text != test.text || inbound.ID != "mtproto:7" || !inbound.Directed || inbound.PairingText != "" || downloads != 0 {
				t.Fatalf("unexpected sticker inbound %+v, downloads %d, error %v", inbound, downloads, err)
			}
			if inbound.Collect == nil {
				if test.file != "" || test.download {
					t.Fatal("sticker attachment could not be collected")
				}
				return
			}
			files, err := inbound.Collect(t.Context())
			if (downloads == 1) != test.download || downloads > 1 {
				t.Fatalf("download called %d times", downloads)
			}
			if test.failed {
				if err == nil || len(files) != 0 {
					t.Fatalf("expected a download failure, got %+v, error %v", files, err)
				}
				return
			}
			if err != nil || len(files) != 1 || files[0].Name != test.file || files[0].Mime != test.fileMIME || !bytes.Equal(files[0].Body, test.payload) {
				t.Fatalf("unexpected sticker attachments %+v, error %v", files, err)
			}
		})
	}
}

func TestInboundTelegramNonStickerMedia(t *testing.T) {
	conn := &connection{context: t.Context(), self: &tg.User{ID: 2}}
	entities := tg.Entities{Users: map[int64]*tg.User{1: {ID: 1}}}
	for _, attr := range []tg.DocumentAttributeClass{&tg.DocumentAttributeVideo{}, &tg.DocumentAttributeCustomEmoji{Alt: "🙂"}} {
		msg := &tg.Message{ID: 7, PeerID: &tg.PeerUser{UserID: 1},
			Media: &tg.MessageMediaDocument{Document: &tg.Document{ID: 42, Attributes: []tg.DocumentAttributeClass{attr}}}}
		got, err := conn.inbound(t.Context(), entities, msg)
		if err != nil || got.ID != "" || got.Collect != nil {
			t.Fatalf("unexpected inbound for %T: %+v, error %v", attr, got, err)
		}
	}
}
