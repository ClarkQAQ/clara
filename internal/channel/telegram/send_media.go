package telegram

import (
	"context"
	"errors"
	"math"

	"github.com/gotd/td/telegram/uploader"
	"github.com/gotd/td/tg"
	"github.com/gotd/td/tgerr"

	"clara-cloud/internal/channel/wire"
)

func (*peerSender) PrepareFile(ctx context.Context, file wire.File) (wire.File, error) {
	switch file.Type {
	case "", wire.AttachmentFile:
		return file, nil
	case wire.AttachmentImage, wire.AttachmentSticker, wire.AttachmentVoice, wire.AttachmentAudio, wire.AttachmentVideo:
		if file.Media != nil {
			return file, nil
		}
		return prepareMedia(ctx, file)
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
	uploaded, err := uploader.NewUploader(conn.api).FromBytes(ctx, file.Name, file.Body)
	if err != nil {
		if conn.handleSessionLoss(err) {
			return wire.ErrUnavailable
		}
		return errors.New("Telegram file could not be uploaded")
	}
	media := uploadedMedia(uploaded, file)
	err = sendReply(replyID, options.TopicID, func(reply tg.InputReplyToClass, id int64) error {
		_, err := conn.api.MessagesSendMedia(ctx, &tg.MessagesSendMediaRequest{
			Peer: peer, ReplyTo: reply, RandomID: id, Media: media,
		})
		return err
	})
	if err == nil || errors.Is(err, wire.ErrQuoteUnavailable) {
		return err
	}
	if conn.handleSessionLoss(err) {
		return wire.ErrUnavailable
	}
	if file.Type != "" && attachmentRejected(err) {
		return wire.ErrAttachmentUnavailable
	}
	return errors.New("Telegram file could not be sent")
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
