package wechat

import (
	"context"
	"crypto/md5"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/url"
	"path"
	"strconv"
	"strings"

	"clara-cloud/internal/channel/wire"
	"clara-code/pkg/util/id"
)

type Adapter struct {
	client      *client
	token, peer string
}

func New(base, cdn, token, peer string) *Adapter {
	return &Adapter{client: newClient(base, cdn), token: token, peer: peer}
}

func QR(ctx context.Context, base string) (string, string, error) {
	answer, err := newClient(base, "").qrCode(ctx, nil)
	return answer.QRCode, answer.QRCodeLink, err
}

type LoginStatus struct{ Status, Token, Peer, Base, Redirect string }

func QRStatus(ctx context.Context, base, code, verify string) (LoginStatus, error) {
	answer, err := newClient(base, "").qrStatus(ctx, code, verify)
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
			if len(files) >= 4 {
				continue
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
			ciphertext, err := a.client.downloadCDN(ctx, a.client.downloadURL(media.EncryptQueryParam))
			if err != nil {
				return cursor, err
			}
			body, err := decryptECB(ciphertext, decoded)
			if err != nil {
				return cursor, err
			}
			files = append(files, wire.File{Name: path.Base(filename), Body: body})
		}
		content := strings.TrimSpace(strings.Join(text, "\n"))
		if content == "" && len(files) == 0 {
			continue
		}
		key := msg.MessageID
		if key == 0 {
			key = msg.Seq
		}
		if key == 0 || msg.ContextToken == "" {
			continue
		}
		if err := emit(wire.Inbound{ID: strconv.FormatInt(key, 10), Peer: msg.FromUserID, Text: content, ReplyKey: msg.ContextToken, Files: files}); err != nil {
			return cursor, err
		}
	}
	if result.GetUpdatesBuf == "" {
		return cursor, nil
	}
	return result.GetUpdatesBuf, nil
}

func (a *Adapter) Send(ctx context.Context, reply, text string) error {
	if reply == "" {
		return fmt.Errorf("WeChat reply context is missing")
	}
	runes := []rune(text)
	for len(runes) > 0 {
		count := min(len(runes), 4000)
		if err := a.send(ctx, reply, outgoingItem{Type: itemText, TextItem: &textItem{Text: string(runes[:count])}}); err != nil {
			return err
		}
		runes = runes[count:]
	}
	return nil
}

func (a *Adapter) send(ctx context.Context, reply string, item outgoingItem) error {
	var value [16]byte
	if _, err := rand.Read(value[:]); err != nil {
		return err
	}
	value[6] = (value[6] & 15) | 64
	value[8] = (value[8] & 63) | 128
	key := fmt.Sprintf("%x-%x-%x-%x-%x", value[:4], value[4:6], value[6:8], value[8:10], value[10:])
	return a.client.sendMessage(ctx, a.token, outgoingMessage{ToUserID: a.peer, ClientID: key, MessageType: messageFromBot, MessageState: 2, ContextToken: reply, ItemList: []outgoingItem{item}})
}

func (*Adapter) Close() error { return nil }

func (a *Adapter) SendFile(ctx context.Context, reply string, file wire.File) error {
	if reply == "" {
		return fmt.Errorf("WeChat reply context is missing")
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
	isImage := strings.HasPrefix(file.Mime, "image/")
	if isImage {
		mediaType = mediaImage
	}
	upload, err := a.client.uploadURL(ctx, a.token, uploadRequest{FileKey: fileID, MediaType: mediaType, ToUserID: a.peer, RawSize: len(file.Body), RawFileMD5: hex.EncodeToString(checksum[:]), FileSize: len(encrypted), AESKey: encodeAESKeyHex(key[:])})
	if err != nil {
		return err
	}
	address := a.client.cdnUploadURL(upload.UploadParam, fileID)
	if upload.UploadFullURL != "" {
		value, err := url.Parse(upload.UploadFullURL)
		trusted, _ := url.Parse(a.client.cdnURL)
		if err != nil || value.User != nil || (value.Host != trusted.Host && !(value.Scheme == "https" && strings.HasSuffix(value.Hostname(), ".weixin.qq.com"))) {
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
	return a.send(ctx, reply, item)
}
