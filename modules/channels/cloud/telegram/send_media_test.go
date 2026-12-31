package telegram

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	"image/png"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"clara/internal/selected/channels/cloud/wire"
	"clara/internal/selected/settings/cloud"
	"clara/pkg/util/transferidle"
	"github.com/gotd/td/bin"
	gotd "github.com/gotd/td/telegram"
	"github.com/gotd/td/tg"
	"github.com/gotd/td/tgerr"
	"github.com/gotd/td/tgmock"
)

func TestSendTypedTelegramMedia(t *testing.T) {
	const payload = "prepared bytes"
	for _, test := range []struct {
		kind       wire.AttachmentType
		name, mime string
		media      *wire.FileMedia
		seconds    int
	}{
		{kind: wire.AttachmentFile, name: "original.png", mime: "image/png"},
		{kind: wire.AttachmentImage, name: "photo.jpg", mime: "image/jpeg", media: &wire.FileMedia{Width: 640, Height: 480}},
		{kind: wire.AttachmentSticker, name: "sticker.webp", mime: "image/webp", media: &wire.FileMedia{Width: 512, Height: 256}},
		{kind: wire.AttachmentVoice, name: "voice.ogg", mime: "audio/ogg", media: &wire.FileMedia{Duration: 400 * time.Millisecond}, seconds: 1},
		{kind: wire.AttachmentAudio, name: "track.m4a", mime: "audio/mp4", media: &wire.FileMedia{Duration: 3200 * time.Millisecond}, seconds: 4},
		{kind: wire.AttachmentVideo, name: "clip.mp4", mime: "video/mp4", media: &wire.FileMedia{
			Duration: 1500 * time.Millisecond, Width: 640, Height: 480, Silent: true, Streamable: true,
		}},
	} {
		t.Run(string(test.kind), func(t *testing.T) {
			ctx := t.Context()
			uploads, sends := 0, 0
			api := tg.NewClient(tgmock.Invoker(func(request bin.Encoder) (bin.Encoder, error) {
				switch request := request.(type) {
				case *tg.UploadSaveFilePartRequest:
					uploads++
					if string(request.Bytes) != payload || request.FilePart != 0 {
						t.Fatalf("unexpected upload: %+v", request)
					}
					return &tg.BoolTrue{}, nil
				case *tg.MessagesSendMediaRequest:
					sends++
					var req tg.MessagesSendMediaRequest
					decodeRequest(t, request, &req)
					reply, _ := req.ReplyTo.(*tg.InputReplyToMessage)
					peer, _ := req.Peer.(*tg.InputPeerUser)
					if peer == nil || peer.UserID != 10 || reply == nil || reply.ReplyToMsgID != 8 || reply.TopMsgID != 5 || req.RandomID == 0 {
						t.Fatalf("unexpected request routing: %+v", req)
					}
					if test.kind == wire.AttachmentImage {
						photo, ok := req.Media.(*tg.InputMediaUploadedPhoto)
						if !ok || photo.File.(*tg.InputFile).Name != test.name {
							t.Fatalf("invalid photo: %+v", req.Media)
						}
						return &tg.UpdateShortSentMessage{ID: 99}, nil
					}
					doc, ok := req.Media.(*tg.InputMediaUploadedDocument)
					if !ok || doc.MimeType != test.mime || doc.ForceFile != (test.kind == wire.AttachmentFile) ||
						doc.File.(*tg.InputFile).Name != test.name || doc.Attributes[0].(*tg.DocumentAttributeFilename).FileName != test.name {
						t.Fatalf("invalid typed document: %+v", req.Media)
					}
					switch test.kind {
					case wire.AttachmentFile:
						if len(doc.Attributes) != 1 {
							t.Fatalf("ordinary file attributes: %+v", doc.Attributes)
						}
					case wire.AttachmentSticker:
						sticker := doc.Attributes[1].(*tg.DocumentAttributeSticker)
						dimensions := doc.Attributes[2].(*tg.DocumentAttributeImageSize)
						if _, empty := sticker.Stickerset.(*tg.InputStickerSetEmpty); !empty || dimensions.W != 512 || dimensions.H != 256 {
							t.Fatalf("sticker attributes: %+v", doc.Attributes)
						}
					case wire.AttachmentVoice, wire.AttachmentAudio:
						audio := doc.Attributes[1].(*tg.DocumentAttributeAudio)
						if audio.Voice != (test.kind == wire.AttachmentVoice) || audio.Duration != test.seconds {
							t.Fatalf("audio attribute: %+v", audio)
						}
					case wire.AttachmentVideo:
						video := doc.Attributes[1].(*tg.DocumentAttributeVideo)
						if !doc.NosoundVideo || !video.Nosound || !video.SupportsStreaming || video.Duration != 1.5 || video.W != 640 || video.H != 480 {
							t.Fatalf("video attribute: %+v", video)
						}
					}
					return &tg.UpdateShortSentMessage{ID: 99}, nil
				default:
					t.Fatalf("unexpected request %T", request)
					return nil, nil
				}
			}))
			adapter := &Adapter{active: &connection{context: ctx, self: &tg.User{ID: 42}, api: api, hashes: emptyHashes{}}}
			sender := adapter.ForPeer("10").(wire.FileSender)
			options := wire.SendOptions{ReplyKey: "8", TopicID: 5}
			file := wire.File{Type: test.kind, Name: test.name, Mime: test.mime, Body: []byte(payload), Media: test.media}
			if err := sender.SendFile(ctx, options, file); err != nil || uploads != 1 || sends != 1 {
				t.Fatalf("sent %d, uploaded %d: %v", sends, uploads, err)
			}
		})
	}
}

func TestSendTelegramMediaPreparesDirectAttachment(t *testing.T) {
	ctx := t.Context()
	var photo bytes.Buffer
	if err := png.Encode(&photo, image.NewNRGBA(image.Rect(0, 0, 32, 24))); err != nil {
		t.Fatal(err)
	}
	uploads, sends := 0, 0
	api := tg.NewClient(tgmock.Invoker(func(request bin.Encoder) (bin.Encoder, error) {
		switch request := request.(type) {
		case *tg.UploadSaveFilePartRequest:
			uploads++
			return &tg.BoolTrue{}, nil
		case *tg.MessagesSendMediaRequest:
			sends++
			if _, ok := request.Media.(*tg.InputMediaUploadedPhoto); !ok {
				t.Fatalf("direct attachment was not prepared as a photo: %+v", request)
			}
			return &tg.UpdateShortSentMessage{ID: 99}, nil
		default:
			t.Fatalf("unexpected request %T", request)
			return nil, nil
		}
	}))
	adapter := &Adapter{active: &connection{context: ctx, self: &tg.User{ID: 42}, api: api, hashes: emptyHashes{}}}
	sender := adapter.ForPeer("10").(wire.FileSender)
	file := wire.File{Type: wire.AttachmentImage, Name: "photo.png", Body: []byte("invalid image bytes")}
	if err := sender.SendFile(ctx, wire.SendOptions{}, file); !errors.Is(err, wire.ErrAttachmentUnavailable) || uploads != 0 || sends != 0 {
		t.Fatalf("invalid photo sent %d, uploaded %d: %v", sends, uploads, err)
	}
	file.Body = photo.Bytes()
	if err := sender.SendFile(ctx, wire.SendOptions{}, file); err != nil || uploads != 1 || sends != 1 {
		t.Fatalf("direct photo sent %d, uploaded %d: %v", sends, uploads, err)
	}
}

func TestSendTelegramLargeFileOverSlowConnection(t *testing.T) {
	const (
		fileSize  = 32 << 20
		partSize  = 512 << 10
		partCount = fileSize / partSize
		partDelay = 24 * time.Second
	)
	file := wire.File{Type: wire.AttachmentFile, Name: "large.pdf", Mime: "application/pdf", Body: make([]byte, fileSize)}
	for offset := range file.Body {
		file.Body[offset] = byte(offset/partSize + offset)
	}
	synctest.Test(t, func(t *testing.T) {
		ctx := transferidle.WithTimeout(t.Context(), 30*time.Second)
		started := time.Now()
		var mu sync.Mutex
		var fileID int64
		parts := make(map[int]bool, partCount)
		sends := 0
		api := tg.NewClient(gotd.InvokeFunc(func(ctx context.Context, input bin.Encoder, output bin.Decoder) error {
			var response bin.Encoder
			switch request := input.(type) {
			case *tg.UploadSaveBigFilePartRequest:
				part := request.FilePart
				if request.FileTotalParts != partCount || part < 0 || part >= partCount || len(request.Bytes) != partSize {
					t.Errorf("unexpected upload part %d/%d with %d bytes", part, request.FileTotalParts, len(request.Bytes))
					return errors.New("invalid upload part")
				}
				if !bytes.Equal(request.Bytes, file.Body[part*partSize:(part+1)*partSize]) {
					t.Errorf("incorrect data in upload part %d", part)
				}
				delay := partDelay
				if part == 0 {
					// Other workers keep this upload active while the first part stalls.
					delay *= 5
				}
				timer := time.NewTimer(delay)
				defer timer.Stop()
				select {
				case <-timer.C:
				case <-ctx.Done():
					return ctx.Err()
				}
				mu.Lock()
				defer mu.Unlock()
				if len(parts) == 0 {
					fileID = request.FileID
				}
				if parts[part] || request.FileID == 0 || request.FileID != fileID {
					t.Errorf("unexpected file ID or duplicate part %d", part)
				}
				parts[part] = true
				response = &tg.BoolTrue{}
			case *tg.MessagesSendMediaRequest:
				mu.Lock()
				defer mu.Unlock()
				sends++
				deadline, ok := ctx.Deadline()
				if !ok || time.Until(deadline) != runtimesettings.DefaultLimits().HTTPTimeout {
					t.Errorf("publication deadline %v, want a fresh HTTP timeout", time.Until(deadline))
				}
				document, ok := request.Media.(*tg.InputMediaUploadedDocument)
				if !ok {
					return fmt.Errorf("unexpected media %T", request.Media)
				}
				uploaded, ok := document.File.(*tg.InputFileBig)
				if !ok || uploaded.ID != fileID || uploaded.Parts != partCount || uploaded.Name != file.Name || len(parts) != partCount {
					t.Errorf("published file %v after %d parts", document.File, len(parts))
				}
				response = &tg.UpdateShortSentMessage{ID: 99}
			default:
				return fmt.Errorf("unexpected request %T", request)
			}
			var buffer bin.Buffer
			if err := response.Encode(&buffer); err != nil {
				return err
			}
			return output.Decode(&buffer)
		}))
		adapter := &Adapter{active: &connection{context: ctx, self: &tg.User{ID: 42}, api: api, hashes: emptyHashes{}}}
		sender := adapter.ForPeer("10").(wire.FileSender)
		if err := sender.SendFile(ctx, wire.SendOptions{}, file); err != nil {
			t.Fatal(err)
		}
		if elapsed := time.Since(started); elapsed <= 350*time.Second || sends != 1 {
			t.Fatalf("sent %d times in %v, want once beyond the old 350-second deadline", sends, elapsed)
		}
	})
}

func TestSendTelegramAttachmentFailure(t *testing.T) {
	for _, test := range []struct {
		name, rpcError string
		code           int
		kind           wire.AttachmentType
		want           error
	}{
		{"photos forbidden", "CHAT_SEND_PHOTOS_FORBIDDEN", 403, wire.AttachmentImage, wire.ErrAttachmentUnavailable},
		{"invalid photo", "PHOTO_INVALID_DIMENSIONS", 400, wire.AttachmentImage, wire.ErrAttachmentUnavailable},
		{"documents forbidden", "CHAT_SEND_DOCS_FORBIDDEN", 403, wire.AttachmentFile, wire.ErrAttachmentUnavailable},
		{"legacy file behavior", "CHAT_SEND_DOCS_FORBIDDEN", 403, "", nil},
		{"ambiguous server error", "INTERNAL", 500, wire.AttachmentImage, nil},
		{"deleted quoted message", "REPLY_MESSAGE_ID_INVALID", 400, wire.AttachmentImage, wire.ErrQuoteUnavailable},
		{"expired Telegram connection", "SESSION_REVOKED", 401, wire.AttachmentImage, wire.ErrUnavailable},
	} {
		t.Run(test.name, func(t *testing.T) {
			ctx, cancel := context.WithCancelCause(t.Context())
			defer cancel(nil)
			sends := 0
			api := tg.NewClient(tgmock.Invoker(func(request bin.Encoder) (bin.Encoder, error) {
				switch request.(type) {
				case *tg.UploadSaveFilePartRequest:
					return &tg.BoolTrue{}, nil
				case *tg.MessagesSendMediaRequest:
					sends++
					return nil, tgerr.New(test.code, test.rpcError)
				default:
					t.Fatalf("unexpected request %T", request)
					return nil, nil
				}
			}))
			conn := &connection{context: ctx, cancel: cancel, self: &tg.User{ID: 42}, api: api, hashes: emptyHashes{}}
			adapter := &Adapter{active: conn}
			file := wire.File{Type: test.kind, Name: "photo.jpg", Mime: "image/jpeg", Body: []byte("prepared bytes"), Media: &wire.FileMedia{Width: 640, Height: 480}}
			err := adapter.ForPeer("10").(wire.FileSender).SendFile(ctx, wire.SendOptions{ReplyKey: "8"}, file)
			if err == nil || sends != 1 || test.want != nil && !errors.Is(err, test.want) || conn.authLost.Load() != (test.want == wire.ErrUnavailable) {
				t.Fatalf("sent %d, auth lost %v, error %v, expected %v", sends, conn.authLost.Load(), err, test.want)
			}
			if test.want == nil && (errors.Is(err, wire.ErrAttachmentUnavailable) || errors.Is(err, wire.ErrUnavailable) || errors.Is(err, wire.ErrQuoteUnavailable)) {
				t.Fatalf("legacy or ambiguous error was unexpectedly classified: %v", err)
			}
		})
	}
}
