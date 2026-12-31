package history

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	ent "clara/ent/cloud"
	"clara/ent/cloud/channelbinding"
	"clara/ent/cloud/conversation"
	"clara/ent/cloud/message"
	"clara/ent/cloud/predicate"
	"clara/internal/selected/channels/cloud/wire"
	"clara/internal/selected/chat/cloud/host"
	turnstate "clara/internal/selected/chat/cloud/turn"
	"clara/pkg/model"
	"clara/pkg/util/id"
)

func MessageReference(row *ent.Message) string {
	return "#" + strconv.FormatInt(row.ID, 10)
}

func MessageReferenceFilter(reference string) predicate.Message {
	number, ok := strings.CutPrefix(reference, "#")
	if ok {
		sequence, err := strconv.ParseInt(number, 10, 64)
		if err == nil && sequence > 0 && strconv.FormatInt(sequence, 10) == number {
			return message.IDEQ(sequence)
		}
	}
	return message.KeyEQ(reference)
}

func ModelChannelReference(channel string) string {
	switch channel {
	case "", "internal", "web":
		return channel
	default:
		return id.Derive("ch", "channel", channel)
	}
}

func ChannelReferenceMatch(reference string, channels []string) (string, error) {
	var result string
	for _, channel := range channels {
		if channel != reference && ModelChannelReference(channel) != reference {
			continue
		}
		if result != "" && result != channel {
			return "", host.ErrInvalid
		}
		result = channel
	}
	return result, nil
}

func NormalizeSendReferences(ctx context.Context, client *ent.Client, account, owner string, in *SendOutput) error {
	if strings.HasPrefix(in.Channel, "ch_") {
		channels, err := client.ChannelBinding.Query().Where(channelbinding.AccountIDEQ(account)).IDs(ctx)
		if err != nil {
			return err
		}
		channel, err := ChannelReferenceMatch(in.Channel, channels)
		if err != nil {
			return err
		}
		if channel == "" {
			// Existing tool calls can be replayed after a channel has been disconnected.
			channels, err := client.Message.Query().Where(message.ConversationIDEQ(owner)).
				Unique(true).Select(message.FieldChannelID).Strings(ctx)
			if err != nil {
				return err
			}
			channel, err = ChannelReferenceMatch(in.Channel, channels)
			if err != nil {
				return err
			}
		}
		if channel != "" {
			in.Channel = channel
		}
	}
	return ResolveModelMessageKey(ctx, client.Message.Query().Where(message.ConversationIDEQ(owner)), &in.ReplyTo)
}

func ResolveModelMessageKey(ctx context.Context, query *ent.MessageQuery, reference *string) error {
	if !strings.HasPrefix(*reference, "#") {
		return nil
	}
	key, err := query.Where(MessageReferenceFilter(*reference)).Select(message.FieldKey).String(ctx)
	if err == nil {
		*reference = key
	}
	return err
}

type ModelMessageReferences map[string]*ent.Message

func LoadModelMessageReferences(ctx context.Context, messages *ent.MessageQuery, keys []string) (ModelMessageReferences, error) {
	refs := make(ModelMessageReferences)
	for batch := range slices.Chunk(keys, 200) {
		rows, err := messages.Clone().Where(message.KeyIn(batch...)).
			Select(message.FieldKey, message.FieldChannelLabel, message.FieldChannelSource).All(ctx)
		if err != nil {
			return nil, err
		}
		for _, row := range rows {
			refs[row.Key] = row
		}
	}
	return refs, nil
}

func (refs ModelMessageReferences) Reference(key string) string {
	if row := refs[key]; row != nil {
		return MessageReference(row)
	}
	return key
}

func (s *Service) ModelMessageReferences(ctx context.Context, j turnstate.Job, messages []model.Message) (ModelMessageReferences, error) {
	var keys, inherited []string
	for _, item := range messages {
		if header, _, ok := ModelInputHeader(item); ok && header.ID != "" {
			keys = append(keys, header.ID)
			if j.Kind == "ordinary" {
				inherited = append(inherited, header.ID)
				keys = append(keys, j.Conversation+":"+header.ID)
			}
		}
	}
	query := s.DB.Message.Query().Where(message.ConversationIDEQ(j.Conversation), message.HasConversationWith(conversation.AccountIDEQ(j.Account)))
	refs, err := LoadModelMessageReferences(ctx, query, keys)
	if err != nil {
		return nil, err
	}
	for _, key := range inherited {
		if row := refs[j.Conversation+":"+key]; refs[key] == nil && row != nil {
			refs[key] = row
		}
	}
	return refs, nil
}

func ModelInputHeader(item model.Message) (MessageHeader, string, bool) {
	if item.Role != model.MessageRoleUser || len(item.Content) == 0 ||
		item.Metadata != nil && item.Metadata.Kind != "user" && item.Metadata.Kind != "steering" {
		return MessageHeader{}, "", false
	}
	part, ok := model.AsMessagePart[model.TextPart](item.Content[0])
	if !ok {
		return MessageHeader{}, "", false
	}
	return ParseMessageHeader(part.Text)
}

func (refs ModelMessageReferences) Project(messages []model.Message) []model.Message {
	if refs == nil {
		return messages
	}
	var projected []model.Message
	for index, item := range messages {
		header, body, ok := ModelInputHeader(item)
		if !ok {
			continue
		}
		row := refs[header.ID]
		if header.ID == "" || row == nil && header.Event != "channel" {
			continue
		}
		if projected == nil {
			projected = slices.Clone(messages)
		}
		reference := ""
		if row != nil {
			reference = MessageReference(row)
			header.ChannelLabel = row.ChannelLabel
			if row.ChannelSource != nil {
				header.Source = row.ChannelSource
			}
		}
		header = header.ForModel(reference)
		item.Content = slices.Clone(item.Content)
		part, _ := model.AsMessagePart[model.TextPart](item.Content[0])
		part.Text = header.Prepend(body)
		item.Content[0] = part
		projected[index] = item
	}
	if projected == nil {
		return messages
	}
	return projected
}

func (header MessageHeader) ForModel(reference string) MessageHeader {
	header.ID, header.Channel = reference, ModelChannelReference(header.Channel)
	if header.Source == nil && header.Event == "channel" {
		platform, _, _ := strings.Cut(header.ChannelLabel, "·")
		switch platform = strings.ToLower(strings.TrimSpace(platform)); platform {
		case "telegram", "wechat":
			header.Source = &wire.InboundSource{Platform: platform}
		}
	}
	return header
}

type messageSender struct {
	ID   string `json:"id,omitempty"`
	Name string `json:"name,omitempty"`
	Kind string `json:"kind,omitempty"`
}

func (header MessageHeader) Prepend(body string) string {
	return header.PrependAt(body, header.zone)
}

func (header MessageHeader) PrependAt(body string, zone *time.Location) string {
	if header.Channel == "" {
		return body
	}
	if zone == nil {
		zone = time.UTC
	}
	timestamp := time.UnixMilli(header.CreatedAt).In(zone).Format(time.RFC3339Nano)
	var output strings.Builder
	fmt.Fprintf(&output, "[channel=%s", header.Channel)
	field, value := "message_id", header.ID
	if header.InboxMessageID != "" {
		field, value = "inbox_message_id", header.InboxMessageID
	}
	if value != "" {
		messageID, _ := json.Marshal(value)
		fmt.Fprintf(&output, " %s=%s", field, messageID)
	}
	fmt.Fprintf(&output, " timestamp=%s", timestamp)
	if source := header.Source; source != nil {
		if source.Platform != "" {
			fmt.Fprintf(&output, " platform=%s", source.Platform)
		}
		if source.Chat != "" {
			fmt.Fprintf(&output, " chat=%s", source.Chat)
		}
		sender := messageSender{ID: source.SenderID, Name: senderName(source.SenderName), Kind: source.SenderKind}
		if sender != (messageSender{}) {
			raw, _ := json.Marshal(sender)
			fmt.Fprintf(&output, " sender=%s", raw)
		}
	}
	fmt.Fprintf(&output, " event=%s]\n%s", header.Event, body)
	return output.String()
}

func senderName(name string) string {
	name = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || unicode.In(r, unicode.Cf, unicode.Zl, unicode.Zp) {
			return ' '
		}
		return r
	}, name)
	runes := []rune(strings.Join(strings.Fields(name), " "))
	return string(runes[:min(64, len(runes))])
}

func ParseMessageHeader(text string) (MessageHeader, string, bool) {
	line, body, hasBody := strings.Cut(text, "\n")
	fields, hasPrefix := strings.CutPrefix(line, "[channel=")
	fields, hasSuffix := strings.CutSuffix(fields, "]")
	channel, fields, hasFields := strings.Cut(fields, " ")
	if !hasBody || !hasPrefix || !hasSuffix || !hasFields || channel == "" || strings.ContainsAny(channel, "\t\r") {
		return MessageHeader{}, text, false
	}
	var header MessageHeader
	field, rawID, _ := strings.Cut(fields, "=")
	if field == "message_id" || field == "inbox_message_id" {
		target := &header.ID
		if field == "inbox_message_id" {
			target = &header.InboxMessageID
		}
		decoder := json.NewDecoder(strings.NewReader(rawID))
		if err := decoder.Decode(target); err != nil || *target == "" {
			return MessageHeader{}, text, false
		}
		var ok bool
		fields, ok = strings.CutPrefix(rawID[decoder.InputOffset():], " ")
		if !ok {
			return MessageHeader{}, text, false
		}
	}
	fields, ok := strings.CutPrefix(fields, "timestamp=")
	timestamp, tail, _ := strings.Cut(fields, " ")
	created, err := time.Parse(time.RFC3339Nano, timestamp)
	if !ok || err != nil {
		return MessageHeader{}, text, false
	}
	header.Channel, header.CreatedAt, header.zone = channel, created.UnixMilli(), created.Location()
	source := &wire.InboundSource{}
	if fields, present := strings.CutPrefix(tail, "platform="); present {
		source.Platform, tail, _ = strings.Cut(fields, " ")
	}
	if fields, present := strings.CutPrefix(tail, "chat="); present {
		source.Chat, tail, _ = strings.Cut(fields, " ")
	}
	if fields, present := strings.CutPrefix(tail, "sender="); present {
		var sender messageSender
		decoder := json.NewDecoder(strings.NewReader(fields))
		if err := decoder.Decode(&sender); err != nil {
			return MessageHeader{}, text, false
		}
		source.SenderID, source.SenderName, source.SenderKind = sender.ID, sender.Name, sender.Kind
		tail, ok = strings.CutPrefix(fields[decoder.InputOffset():], " ")
		if !ok {
			return MessageHeader{}, text, false
		}
	}
	if *source != (wire.InboundSource{}) {
		header.Source = source
	}
	header.Event, ok = strings.CutPrefix(tail, "event=")
	if !ok || header.Event == "" || strings.ContainsAny(header.Event, " \t\r") {
		return MessageHeader{}, text, false
	}
	return header, body, true
}
