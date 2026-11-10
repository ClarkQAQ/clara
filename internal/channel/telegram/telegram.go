package telegram

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/url"
	"path"
	"strconv"
	"strings"
	"time"

	"clara-cloud/internal/channel/wire"
)

type Adapter struct {
	base, token, peer string
	client            *http.Client
}

func New(base, token, peer string) *Adapter {
	return &Adapter{base: strings.TrimRight(base, "/"), token: token, peer: peer, client: &http.Client{Timeout: 35 * time.Second}}
}

func (a *Adapter) request(ctx context.Context, method string, request any, response any) error {
	raw, err := json.Marshal(request)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, a.base+"/bot"+a.token+"/"+method, bytes.NewReader(raw))
	if err != nil {
		return fmt.Errorf("invalid Telegram endpoint")
	}
	req.Header.Set("Content-Type", "application/json")
	result, err := a.client.Do(req)
	if err != nil {
		return fmt.Errorf("Telegram request did not complete")
	}
	defer result.Body.Close()
	var envelope struct {
		OK     bool
		Result json.RawMessage
	}
	if err := json.NewDecoder(io.LimitReader(result.Body, 4<<20)).Decode(&envelope); err != nil {
		return err
	}
	if result.StatusCode != http.StatusOK || !envelope.OK {
		return fmt.Errorf("Telegram API rejected %s", method)
	}
	if response != nil {
		return json.Unmarshal(envelope.Result, response)
	}
	return nil
}

func (a *Adapter) Receive(ctx context.Context, cursor string, emit wire.Receiver) (string, error) {
	offset, _ := strconv.ParseInt(cursor, 10, 64)
	var updates []struct {
		ID      int64 `json:"update_id"`
		Message *struct {
			ID       int64 `json:"message_id"`
			Chat     struct{ ID int64 }
			Text     string
			Caption  string
			Document *struct {
				ID   string `json:"file_id"`
				Name string `json:"file_name"`
				Mime string `json:"mime_type"`
			}
			Photo []struct {
				ID string `json:"file_id"`
			}
		}
	}
	if err := a.request(ctx, "getUpdates", map[string]any{"offset": offset, "timeout": 25, "allowed_updates": []string{"message"}}, &updates); err != nil {
		return cursor, err
	}
	for _, update := range updates {
		offset = max(offset, update.ID+1)
		message := update.Message
		if message == nil || strconv.FormatInt(message.Chat.ID, 10) != a.peer {
			continue
		}
		text := strings.TrimSpace(message.Text)
		if text == "" {
			text = strings.TrimSpace(message.Caption)
		}
		var files []wire.File
		if message.Document != nil {
			data, err := a.download(ctx, message.Document.ID)
			if err != nil {
				return cursor, err
			}
			files = append(files, wire.File{Name: message.Document.Name, Mime: message.Document.Mime, Body: data})
		} else if count := len(message.Photo); count > 0 {
			data, err := a.download(ctx, message.Photo[count-1].ID)
			if err != nil {
				return cursor, err
			}
			files = append(files, wire.File{Name: "photo.jpg", Mime: "image/jpeg", Body: data})
		}
		if text == "" && len(files) == 0 {
			continue
		}
		if err := emit(wire.Inbound{ID: strconv.FormatInt(update.ID, 10), Peer: a.peer, Text: text, ReplyKey: strconv.FormatInt(message.ID, 10), Files: files}); err != nil {
			return cursor, err
		}
	}
	return strconv.FormatInt(offset, 10), nil
}

func (a *Adapter) Send(ctx context.Context, reply, text string) error {
	content := []rune(text)
	for len(content) > 0 {
		n := min(2000, len(content))
		params := map[string]any{"chat_id": a.peer, "text": string(content[:n])}
		if replyID, err := strconv.ParseInt(reply, 10, 64); err == nil {
			params["reply_parameters"] = map[string]any{"message_id": replyID, "allow_sending_without_reply": true}
		}
		if err := a.request(ctx, "sendMessage", params, nil); err != nil {
			return err
		}
		content = content[n:]
		reply = ""
	}
	return nil
}

func (*Adapter) Close() error { return nil }

func (a *Adapter) download(ctx context.Context, key string) ([]byte, error) {
	var file struct {
		Path string `json:"file_path"`
	}
	if err := a.request(ctx, "getFile", map[string]string{"file_id": key}, &file); err != nil {
		return nil, err
	}
	if file.Path == "" || strings.HasPrefix(file.Path, "/") || path.Clean(file.Path) != file.Path || strings.HasPrefix(file.Path, "..") {
		return nil, fmt.Errorf("Telegram returned an invalid file path")
	}
	parts := strings.Split(file.Path, "/")
	for i := range parts {
		parts[i] = url.PathEscape(parts[i])
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, a.base+"/file/bot"+a.token+"/"+strings.Join(parts, "/"), nil)
	if err != nil {
		return nil, fmt.Errorf("invalid Telegram file request")
	}
	result, err := a.client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("Telegram file could not be fetched")
	}
	defer result.Body.Close()
	if result.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("Telegram file fetch returned HTTP %d", result.StatusCode)
	}
	const limit = 20 << 20
	body, err := io.ReadAll(io.LimitReader(result.Body, limit+1))
	if len(body) > limit {
		return nil, fmt.Errorf("Telegram file exceeds the download limit")
	}
	return body, err
}

func (a *Adapter) SendFile(ctx context.Context, reply string, file wire.File) error {
	var body bytes.Buffer
	form := multipart.NewWriter(&body)
	if err := form.WriteField("chat_id", a.peer); err != nil {
		return err
	}
	if replyID, err := strconv.ParseInt(reply, 10, 64); err == nil {
		value, _ := json.Marshal(map[string]any{"message_id": replyID, "allow_sending_without_reply": true})
		if err := form.WriteField("reply_parameters", string(value)); err != nil {
			return err
		}
	}
	part, err := form.CreateFormFile("document", file.Name)
	if err != nil {
		return err
	}
	if _, err := part.Write(file.Body); err != nil {
		return err
	}
	if err := form.Close(); err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, a.base+"/bot"+a.token+"/sendDocument", &body)
	if err != nil {
		return fmt.Errorf("invalid Telegram send request")
	}
	req.Header.Set("Content-Type", form.FormDataContentType())
	result, err := a.client.Do(req)
	if err != nil {
		return fmt.Errorf("Telegram file send did not complete")
	}
	defer result.Body.Close()
	var envelope struct{ OK bool }
	if result.StatusCode != http.StatusOK || json.NewDecoder(io.LimitReader(result.Body, 1<<20)).Decode(&envelope) != nil || !envelope.OK {
		return fmt.Errorf("Telegram API rejected the file send")
	}
	return nil
}
