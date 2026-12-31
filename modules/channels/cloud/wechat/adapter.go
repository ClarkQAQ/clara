package wechat

import (
	"bytes"
	"context"
	"crypto/md5"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"net/http"
	"net/url"
	"path"
	"strconv"
	"strings"
	"time"

	"clara/internal/selected/channels/cloud/wire"
	"clara/internal/selected/settings/cloud"
	"clara/pkg/util/id"
	"clara/pkg/util/transferidle"
	_ "golang.org/x/image/webp"
)

type Adapter struct {
	MaxUploadBytes  func() int64
	DownloadTimeout func(context.Context) (time.Duration, error)
	client          *client
	token, peer     string
}

func New(base, cdn, token, peer string, limits func() runtimesettings.Limits) *Adapter {
	return &Adapter{MaxUploadBytes: func() int64 { return runtimesettings.Defaults().Storage.MaxFileBytes }, client: newClient(base, cdn, limits), token: token, peer: peer}
}

func QR(ctx context.Context, base string, limits func() runtimesettings.Limits) (string, string, error) {
	answer, err := newClient(base, "", limits).qrCode(ctx, nil)
	return answer.QRCode, answer.QRCodeLink, err
}

type LoginStatus struct{ Status, Token, Peer, Base, Redirect string }

func QRStatus(ctx context.Context, base, code, verify string, limits func() runtimesettings.Limits) (LoginStatus, error) {
	answer, err := newClient(base, "", limits).qrStatus(ctx, code, verify)
	return LoginStatus{answer.Status, answer.BotToken, answer.UserID, answer.BaseURL, answer.RedirectHost}, err
}

func (a *Adapter) Receive(ctx context.Context, cursor string, emit wire.Receiver) (string, error) {
	result, err := a.client.getUpdates(ctx, a.token, cursor)
	if err != nil {
		return cursor, err
	}
	for _, raw := range result.Msgs {
		var msg wireMessage
		if json.Unmarshal(raw, &msg) != nil || msg.MessageType != messageFromUser || msg.FromUserID != a.peer {
			continue
		}
		var text []string
		var files []wire.File
		for _, item := range msg.ItemList {
			if item.TextItem != nil {
				text = append(text, item.TextItem.Text)
			}
			if item.VoiceItem != nil && item.VoiceItem.Text != "" {
				text = append(text, item.VoiceItem.Text)
			}
			var media *cdnMedia
			var filename, override string
			switch {
			case item.ImageItem != nil:
				media, filename, override = item.ImageItem.Media, "image.jpg", item.ImageItem.AESKey
			case item.FileItem != nil:
				media, filename = item.FileItem.Media, item.FileItem.FileName
			}
			if media == nil || media.EncryptQueryParam == "" {
				continue
			}
			key := media.AESKey
			if override != "" {
				key = override
			}
			decoded, err := decodeAESKey(key)
			if err != nil {
				return cursor, err
			}
			download := ctx
			if a.DownloadTimeout != nil {
				timeout, err := a.DownloadTimeout(ctx)
				if err != nil {
					return cursor, err
				}
				download = transferidle.WithTimeout(ctx, timeout)
			}
			limit := a.MaxUploadBytes()
			ciphertext, err := a.client.downloadCDN(download, a.client.downloadURL(media.EncryptQueryParam), limit)
			var oversized *wire.FileSizeError
			if errors.As(err, &oversized) {
				text = append(text, "["+oversized.Error()+"]")
				continue
			}
			if err != nil {
				return cursor, err
			}
			body, err := decryptECB(ciphertext, decoded)
			if err != nil {
				return cursor, err
			}
			if int64(len(body)) > limit {
				text = append(text, "["+(&wire.FileSizeError{Limit: limit}).Error()+"]")
				continue
			}
			files = append(files, wire.File{Name: path.Base(filename), Body: body})
		}
		content := strings.TrimSpace(strings.Join(text, "\n"))
		if content == "" && len(files) == 0 {
			continue
		}
		var nativeID string
		if id, err := strconv.ParseUint(msg.MessageID.String(), 10, 64); err == nil && id != 0 {
			nativeID = strconv.FormatUint(id, 10)
		}
		key := nativeID
		if key == "" && msg.Seq != 0 {
			key = strconv.FormatInt(msg.Seq, 10)
		}
		if key == "" || msg.ContextToken == "" {
			continue
		}
		if err := emit(wire.Inbound{
			ID: key, Peer: msg.FromUserID, Text: content, ReplyKey: msg.ContextToken, Files: files,
			Source:   wire.InboundSource{Platform: "wechat", Chat: wire.ChatPrivate, SenderKind: wire.SenderUser, SenderID: msg.FromUserID},
			Metadata: wire.InboundMetadata{NativeMessageID: nativeID},
		}); err != nil {
			return cursor, err
		}
	}
	if result.GetUpdatesBuf == "" {
		return cursor, nil
	}
	return result.GetUpdatesBuf, nil
}

func (a *Adapter) Send(ctx context.Context, options wire.SendOptions, text string) error {
	if options.ContextToken == "" {
		return fmt.Errorf("WeChat delivery context is missing")
	}
	runes := []rune(text)
	for len(runes) > 0 {
		count := min(len(runes), 4000)
		if err := a.send(ctx, options, outgoingItem{Type: itemText, TextItem: &textItem{Text: string(runes[:count])}}); err != nil {
			return err
		}
		options.QuoteMessageID = ""
		runes = runes[count:]
	}
	return nil
}

func (a *Adapter) send(ctx context.Context, options wire.SendOptions, item outgoingItem) error {
	if options.QuoteMessageID != "" {
		item.RefMsg = &refMessage{ServerID: options.QuoteMessageID}
	}
	var value [16]byte
	if _, err := rand.Read(value[:]); err != nil {
		return err
	}
	value[6] = (value[6] & 15) | 64
	value[8] = (value[8] & 63) | 128
	key := fmt.Sprintf("%x-%x-%x-%x-%x", value[:4], value[4:6], value[6:8], value[8:10], value[10:])
	return a.client.sendMessage(ctx, a.token, outgoingMessage{ToUserID: a.peer, ClientID: key, MessageType: messageFromBot, MessageState: 2, ContextToken: options.ContextToken, ItemList: []outgoingItem{item}})
}

func (*Adapter) Close() error { return nil }

func (a *Adapter) Typing(ctx context.Context, options wire.TypingOptions) (wire.TypingSession, error) {
	ticket, err := a.client.getConfig(ctx, a.token, a.peer, options.ContextToken)
	if err != nil {
		return nil, err
	}
	if ticket == "" {
		return nil, wire.ErrUnavailable
	}
	return typingSession{adapter: a, ticket: ticket}, nil
}

type typingSession struct {
	adapter *Adapter
	ticket  string
}

func (t typingSession) SetTyping(ctx context.Context, active bool) error {
	status := typingStop
	if active {
		status = typingStart
	}
	return t.adapter.client.sendTyping(ctx, t.adapter.token, t.adapter.peer, t.ticket, status)
}

func (a *Adapter) PrepareFile(ctx context.Context, file wire.File) (wire.File, error) {
	if err := ctx.Err(); err != nil {
		return wire.File{}, err
	}
	switch file.Type {
	case "", wire.AttachmentFile:
		return file, nil
	case wire.AttachmentSticker, wire.AttachmentImage:
		file.Type = wire.AttachmentImage
		maxPixels := a.client.limits().ImagePixels
		config, format, err := image.DecodeConfig(bytes.NewReader(file.Body))
		if err != nil || config.Width <= 0 || config.Height <= 0 || config.Width > maxPixels/config.Height ||
			(format != "jpeg" && format != "png" && format != "gif" && format != "webp") {
			return wire.File{}, fmt.Errorf("%w: WeChat images must be JPEG, PNG, GIF, or WebP within the image size limit", wire.ErrAttachmentUnavailable)
		}
		if _, _, err := image.Decode(bytes.NewReader(file.Body)); err != nil {
			return wire.File{}, fmt.Errorf("%w: invalid WeChat image", wire.ErrAttachmentUnavailable)
		}
		file.Mime = "image/" + format
		file.Media = &wire.FileMedia{Width: config.Width, Height: config.Height}
		return file, nil
	default:
		return wire.File{}, wire.ErrAttachmentUnavailable
	}
}

func (a *Adapter) SendFile(ctx context.Context, options wire.SendOptions, file wire.File) error {
	if options.ContextToken == "" {
		return fmt.Errorf("WeChat delivery context is missing")
	}
	if file.Media == nil {
		var err error
		file, err = a.PrepareFile(ctx, file)
		if err != nil {
			return err
		}
	}
	var key [16]byte
	if _, err := rand.Read(key[:]); err != nil {
		return err
	}
	encrypted, err := encryptECB(file.Body, key[:])
	if err != nil {
		return err
	}
	fileID := id.New("media")
	checksum := md5.Sum(file.Body) // iLink requires a plaintext MD5 for its upload API.
	mediaType := mediaFile
	isImage := file.Type == wire.AttachmentImage || file.Type == "" && strings.HasPrefix(file.Mime, "image/")
	if isImage {
		mediaType = mediaImage
	}
	upload, err := a.client.uploadURL(ctx, a.token, uploadRequest{FileKey: fileID, MediaType: mediaType, ToUserID: a.peer, RawSize: len(file.Body), RawFileMD5: hex.EncodeToString(checksum[:]), FileSize: len(encrypted), AESKey: encodeAESKeyHex(key[:])})
	if err != nil {
		return attachmentSendError(file.Type, err)
	}
	address := a.client.cdnUploadURL(upload.UploadParam, fileID)
	if upload.UploadFullURL != "" {
		value, err := url.Parse(upload.UploadFullURL)
		trusted, _ := url.Parse(a.client.cdnURL)
		if err != nil || value.User != nil || value.Host != trusted.Host &&
			(value.Scheme != "https" || !strings.HasSuffix(value.Hostname(), ".weixin.qq.com")) {
			return fmt.Errorf("WeChat supplied an invalid upload host")
		}
		address = upload.UploadFullURL
	}
	param, err := a.client.uploadCDN(ctx, address, encrypted, upload.UploadParam)
	if err != nil {
		return err
	}
	media := cdnMedia{EncryptQueryParam: param, AESKey: encodeAESKeyBase64(key[:]), EncryptType: 1}
	var item outgoingItem
	if isImage {
		item = outgoingItem{Type: itemImage, ImageItem: &outgoingImage{Media: media, MidSize: len(encrypted)}}
	} else {
		item = outgoingItem{Type: itemFile, FileItem: &outgoingFile{Media: media, FileName: file.Name, Len: strconv.Itoa(len(file.Body))}}
	}
	return attachmentSendError(file.Type, a.send(ctx, options, item))
}

func attachmentSendError(typ wire.AttachmentType, err error) error {
	var response *apiError
	if typ != "" && errors.As(err, &response) &&
		(response.status == http.StatusRequestEntityTooLarge || response.status == http.StatusUnsupportedMediaType) {
		return wire.ErrAttachmentUnavailable
	}
	return err
}
