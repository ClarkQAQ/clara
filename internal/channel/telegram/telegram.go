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
	"unicode/utf16"

	"clara-cloud/internal/cache"
	"clara-cloud/internal/channel/wire"
)

type Adapter struct {
	base, token, peer string
	client            *http.Client
	identity          *cache.Cache[struct{}, botIdentity]
}

func New(base, token, peer string) *Adapter {
	return newAdapter(strings.TrimRight(base, "/"), token, peer, &http.Client{Timeout: 35 * time.Second})
}

func newAdapter(base, token, peer string, client *http.Client) *Adapter {
	adapter := &Adapter{base: base, token: token, peer: peer, client: client}
	if peer == "" {
		adapter.identity = cache.New[struct{}, botIdentity](cache.TelegramIdentity)
	}
	return adapter
}

type botIdentity struct {
	ID       int64
	Username string
}

func (a *Adapter) Username() string {
	if a.identity == nil {
		return ""
	}
	bot, _ := a.identity.GetIfPresent(struct{}{})
	return bot.Username
}

func (a *Adapter) ForPeer(peer string) wire.Adapter {
	return newAdapter(a.base, a.token, peer, a.client)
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

type messageEntity struct {
	Type           string
	Offset, Length int
	User           struct{ ID int64 }
}

type updateMessage struct {
	ID   int64 `json:"message_id"`
	Chat struct {
		ID   int64
		Type string
	}
	From struct {
		IsBot bool `json:"is_bot"`
	}
	ReplyTo struct {
		From struct{ ID int64 }
	} `json:"reply_to_message"`
	Text            string
	Caption         string
	Entities        []messageEntity
	CaptionEntities []messageEntity `json:"caption_entities"`
	Document        *struct {
		ID   string `json:"file_id"`
		Name string `json:"file_name"`
		Mime string `json:"mime_type"`
	}
	Photo []struct {
		ID string `json:"file_id"`
	}
}

func (a *Adapter) Receive(ctx context.Context, cursor string, emit wire.Receiver) (string, error) {
	var bot botIdentity
	shared := a.peer == ""
	if shared {
		var err error
		bot, err = a.identity.Get(ctx, struct{}{}, a.loadIdentity)
		if err != nil {
			return cursor, err
		}
	}
	offset, _ := strconv.ParseInt(cursor, 10, 64)
	var updates []struct {
		ID      int64 `json:"update_id"`
		Message *updateMessage
	}
	if err := a.request(ctx, "getUpdates", map[string]any{"offset": offset, "timeout": 25, "allowed_updates": []string{"message"}}, &updates); err != nil {
		return cursor, err
	}
	for _, update := range updates {
		offset = max(offset, update.ID+1)
		message := update.Message
		if message == nil || message.From.IsBot || message.Chat.ID == 0 {
			continue
		}
		peer := strconv.FormatInt(message.Chat.ID, 10)
		group := message.Chat.Type == "group" || message.Chat.Type == "supergroup"
		if (shared && !group && message.Chat.Type != "private") || (!shared && peer != a.peer) {
			continue
		}
		plain := strings.TrimSpace(message.Text)
		text := plain
		if text == "" {
			text = strings.TrimSpace(message.Caption)
		}
		collect := a.mediaCollector(message)
		if text == "" && collect == nil {
			continue
		}
		reply := strconv.FormatInt(message.ID, 10)
		inbound := wire.Inbound{
			ID: strconv.FormatInt(update.ID, 10), Peer: peer, Text: text, ReplyKey: reply,
			Group: group, Directed: !group, PairingText: plain, Collect: collect,
		}
		if shared {
			if !message.setAddressing(&bot, &inbound) {
				continue
			}
			inbound.Respond = func(ctx context.Context, text string) error {
				return a.sendTo(ctx, peer, reply, text)
			}
		} else if collect != nil {
			files, err := collect(ctx)
			if err != nil {
				return cursor, err
			}
			inbound.Files, inbound.Collect = files, nil
		}
		if err := emit(inbound); err != nil {
			return cursor, err
		}
	}
	return strconv.FormatInt(offset, 10), nil
}

func (a *Adapter) loadIdentity(ctx context.Context, _ struct{}) (botIdentity, error) {
	var bot botIdentity
	if err := a.request(ctx, "getMe", struct{}{}, &bot); err != nil {
		return botIdentity{}, err
	}
	tokenID, _, _ := strings.Cut(a.token, ":")
	configuredID, _ := strconv.ParseInt(tokenID, 10, 64)
	if bot.ID <= 0 || bot.ID != configuredID || bot.Username == "" {
		return botIdentity{}, fmt.Errorf("Telegram returned an invalid bot identity")
	}
	return bot, nil
}

func (m *updateMessage) setAddressing(bot *botIdentity, inbound *wire.Inbound) bool {
	for command := range strings.FieldsSeq(inbound.PairingText) {
		name, target, hasTarget := strings.Cut(command, "@")
		if !strings.EqualFold(name, "/pair") {
			break
		}
		if (hasTarget && !strings.EqualFold(target, bot.Username)) || (!hasTarget && inbound.Group) {
			return false
		}
		inbound.Directed = true
		inbound.PairingCommand = true
		inbound.PairingText = strings.TrimSpace(inbound.PairingText[len(command):])
		return true
	}
	inbound.Directed = !inbound.Group || m.directedAt(bot)
	return true
}

func (m *updateMessage) directedAt(bot *botIdentity) bool {
	if m.ReplyTo.From.ID == bot.ID {
		return true
	}
	text, entities := m.Text, m.Entities
	if text == "" {
		text, entities = m.Caption, m.CaptionEntities
	}
	units := utf16.Encode([]rune(text))
	for _, entity := range entities {
		if entity.Type == "text_mention" && entity.User.ID == bot.ID {
			return true
		}
		if entity.Offset < 0 || entity.Offset >= len(units) || entity.Length <= 0 || entity.Length > len(units)-entity.Offset {
			continue
		}
		if entity.Type != "mention" && entity.Type != "bot_command" {
			continue
		}
		value := string(utf16.Decode(units[entity.Offset : entity.Offset+entity.Length]))
		if entity.Type == "bot_command" && entity.Offset == 0 {
			_, target, found := strings.Cut(value, "@")
			if found && strings.EqualFold(target, bot.Username) {
				return true
			}
		}
		if entity.Type == "mention" && strings.EqualFold(value, "@"+bot.Username) {
			return true
		}
	}
	return false
}

func (a *Adapter) mediaCollector(message *updateMessage) func(context.Context) ([]wire.File, error) {
	var key string
	var file wire.File
	if message.Document != nil {
		key = message.Document.ID
		file.Name, file.Mime = message.Document.Name, message.Document.Mime
	} else if count := len(message.Photo); count > 0 {
		key = message.Photo[count-1].ID
		file.Name, file.Mime = "photo.jpg", "image/jpeg"
	}
	if key == "" {
		return nil
	}
	return func(ctx context.Context) ([]wire.File, error) {
		data, err := a.download(ctx, key)
		if err != nil {
			return nil, err
		}
		result := file
		result.Body = data
		return []wire.File{result}, nil
	}
}

func (a *Adapter) Send(ctx context.Context, reply, text string) error {
	return a.sendTo(ctx, a.peer, reply, text)
}

func (a *Adapter) sendTo(ctx context.Context, peer, reply, text string) error {
	content := []rune(text)
	for len(content) > 0 {
		n := min(2000, len(content))
		params := map[string]any{"chat_id": peer, "text": string(content[:n])}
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

func (a *Adapter) Close() error {
	if a.identity != nil {
		a.identity.Close()
	}
	return nil
}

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
