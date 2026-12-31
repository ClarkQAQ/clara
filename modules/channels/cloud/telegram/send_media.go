package telegram

import (
	"context"
	"errors"
	"math"
	"net"
	"sync"
	"syscall"
	"time"

	"clara/internal/selected/channels/cloud/wire"
	"clara/pkg/util/transferidle"
	"github.com/gotd/td/constant"
	"github.com/gotd/td/telegram/uploader"
	"github.com/gotd/td/tg"
	"github.com/gotd/td/tgerr"
)

func (p *peerSender) PrepareFile(ctx context.Context, file wire.File) (wire.File, error) {
	switch file.Type {
	case "", wire.AttachmentFile:
		return file, nil
	case wire.AttachmentImage, wire.AttachmentSticker, wire.AttachmentVoice, wire.AttachmentAudio, wire.AttachmentVideo:
		if file.Media != nil {
			return file, nil
		}
		return prepareMedia(ctx, file, p.adapter.options.limits().ImagePixels)
	default:
		return wire.File{}, wire.ErrAttachmentUnavailable
	}
}

func (p *peerSender) SendFile(ctx context.Context, options wire.SendOptions, file wire.File) error {
	replyID, err := replyMessageID(options.ReplyKey)
	if err != nil {
		return err
	}
	file, err = p.PrepareFile(ctx, file)
	if err != nil {
		return err
	}
	conn, peer, err := p.resolve(ctx)
	if err != nil {
		return err
	}
	uploaded, err := p.uploadFile(ctx, conn, file)
	if err != nil {
		return err
	}
	if ctx.Err() != nil || conn.context.Err() != nil {
		return wire.ErrUnavailable
	}
	media := uploadedMedia(uploaded, file)
	send, cancel := context.WithTimeout(ctx, p.adapter.options.limits().HTTPTimeout)
	defer cancel()
	started := time.Now()
	err = sendReply(replyID, options.TopicID, func(reply tg.InputReplyToClass, id int64) error {
		_, err := conn.api.MessagesSendMedia(send, &tg.MessagesSendMediaRequest{
			Peer: peer, ReplyTo: reply, RandomID: id, Media: media,
		})
		return err
	})
	if err == nil || errors.Is(err, wire.ErrQuoteUnavailable) {
		return err
	}
	p.adapter.logFileFailure(ctx, "publish", len(file.Body), started, err)
	if conn.handleSessionLoss(err) {
		return wire.ErrUnavailable
	}
	if file.Type != "" && attachmentRejected(err) {
		return wire.ErrAttachmentUnavailable
	}
	return errors.New("Telegram file could not be sent")
}

// gotd confirms parts concurrently. Its cumulative byte counter advances once
// per saved part, even when callbacks arrive out of order.
type uploadProgress struct {
	mu       sync.Mutex
	uploaded int64
	idle     *transferidle.Monitor
}

func (u *uploadProgress) Chunk(ctx context.Context, state uploader.ProgressState) error {
	u.mu.Lock()
	defer u.mu.Unlock()
	if state.Uploaded > u.uploaded {
		u.uploaded = state.Uploaded
		u.idle.Progress()
	}
	return context.Cause(ctx)
}

func (p *peerSender) uploadFile(ctx context.Context, conn *connection, file wire.File) (tg.InputFileClass, error) {
	size := len(file.Body)
	client := uploader.NewUploader(conn.api)
	if size > constant.UploadMaxSmallSize {
		client.WithPartSize(uploader.MaximumPartSize).WithThreads(4)
	}
	upload, idle := transferidle.Start(ctx, transferidle.Timeout(ctx, p.adapter.options.limits().HTTPTimeout))
	defer idle.Stop()
	client.WithProgress(&uploadProgress{idle: idle})
	stop := context.AfterFunc(conn.context, idle.Stop)
	defer stop()
	started := time.Now()
	result, err := client.FromBytes(transferidle.WithOwner(upload), file.Name, file.Body)
	if cause := context.Cause(upload); cause != nil {
		err = cause
	}
	if err == nil {
		return result, nil
	}
	p.adapter.logFileFailure(ctx, "upload", size, started, err)
	// An upload RPC can report a closed transport before the adapter observes disconnection.
	if conn.handleSessionLoss(err) || ctx.Err() != nil || conn.context.Err() != nil || errors.Is(err, context.Canceled) ||
		errors.Is(err, net.ErrClosed) || errors.Is(err, syscall.ECONNRESET) || errors.Is(err, syscall.EPIPE) {
		return nil, wire.ErrUnavailable
	}
	return nil, wire.ErrAttachmentUnavailable
}

func uploadedMedia(uploaded tg.InputFileClass, file wire.File) tg.InputMediaClass {
	if file.Type == wire.AttachmentImage {
		return &tg.InputMediaUploadedPhoto{File: uploaded}
	}
	mime := file.Mime
	if mime == "" {
		mime = "application/octet-stream"
	}
	document := &tg.InputMediaUploadedDocument{
		File:       uploaded,
		MimeType:   mime,
		Attributes: []tg.DocumentAttributeClass{&tg.DocumentAttributeFilename{FileName: file.Name}},
	}
	switch file.Type {
	case wire.AttachmentSticker:
		document.Attributes = append(document.Attributes,
			&tg.DocumentAttributeSticker{Stickerset: &tg.InputStickerSetEmpty{}},
			&tg.DocumentAttributeImageSize{W: file.Media.Width, H: file.Media.Height})
	case wire.AttachmentVoice, wire.AttachmentAudio:
		document.Attributes = append(document.Attributes, &tg.DocumentAttributeAudio{
			Voice: file.Type == wire.AttachmentVoice, Duration: max(1, int(math.Ceil(file.Media.Duration.Seconds()))),
		})
	case wire.AttachmentVideo:
		document.NosoundVideo = file.Media.Silent
		document.Attributes = append(document.Attributes, &tg.DocumentAttributeVideo{
			Duration: file.Media.Duration.Seconds(), W: file.Media.Width, H: file.Media.Height,
			Nosound: file.Media.Silent, SupportsStreaming: file.Media.Streamable,
		})
	default:
		document.ForceFile = true
	}
	return document
}

func attachmentRejected(err error) bool {
	return tgerr.Is(err,
		"CHAT_SEND_AUDIOS_FORBIDDEN", "CHAT_SEND_DOCS_FORBIDDEN", "CHAT_SEND_MEDIA_FORBIDDEN", "CHAT_SEND_PHOTOS_FORBIDDEN",
		"CHAT_SEND_STICKERS_FORBIDDEN", "CHAT_SEND_VIDEOS_FORBIDDEN", "CHAT_SEND_VOICES_FORBIDDEN", "VOICE_MESSAGES_FORBIDDEN",
		"DOCUMENT_INVALID", "IMAGE_PROCESS_FAILED", "MEDIA_EMPTY", "MEDIA_FILE_INVALID", "MEDIA_INVALID",
		"PHOTO_EXT_INVALID", "PHOTO_INVALID_DIMENSIONS", "STICKER_INVALID", "VIDEO_CONTENT_TYPE_INVALID",
	)
}
