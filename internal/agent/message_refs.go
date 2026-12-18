package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	"clara/internal/channel/wire"
	"clara/internal/db/ent"
	"clara/internal/db/ent/channelbinding"
	"clara/internal/db/ent/conversation"
	"clara/internal/db/ent/message"
	"clara/internal/db/ent/predicate"
	"clara/internal/id"
	"clara/pkg/model"
)

func messageSequence(row *ent.Message) int64 {
	if row.ReferenceSequence > 0 {
		return row.ReferenceSequence
	}
	return row.ID
}

func messageReference(row *ent.Message) string {
	return "#" + strconv.FormatInt(messageSequence(row), 10)
}

func messageReferenceFilter(reference string) predicate.Message {
	number, ok := strings.CutPrefix(reference, "#")
	if ok {
		sequence, err := strconv.ParseInt(number, 10, 64)
		if err == nil && sequence > 0 && strconv.FormatInt(sequence, 10) == number {
			return message.Or(message.ReferenceSequenceEQ(sequence),
				message.And(message.ReferenceSequenceEQ(0), message.IDEQ(sequence)))
		}
	}
	return message.KeyEQ(reference)
}

func modelChannelReference(channel string) string {
	switch channel {
	case "", "internal", "web":
		return channel
	default:
		return id.Derive("ch", "channel", channel)
	}
}

func channelReferenceMatch(reference string, channels []string) (string, error) {
	var result string
	for _, channel := range channels {
		if channel != reference && modelChannelReference(channel) != reference {
			continue
		}
		if result != "" && result != channel {
			return "", ErrInvalid
		}
		result = channel
	}
	return result, nil
}

func normalizeSendReferences(ctx context.Context, client *ent.Client, account, owner string, in *SendOutput) error {
	if strings.HasPrefix(in.Channel, "ch_") {
		channels, err := client.ChannelBinding.Query().Where(channelbinding.AccountIDEQ(account)).IDs(ctx)
		if err != nil {
			return err
		}
		channel, err := channelReferenceMatch(in.Channel, channels)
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
			channel, err = channelReferenceMatch(in.Channel, channels)
			if err != nil {
				return err
			}
		}
		if channel != "" {
			in.Channel = channel
		}
	}
	return resolveModelMessageKey(ctx, client.Message.Query().Where(message.ConversationIDEQ(owner)), &in.ReplyTo)
}

func resolveModelMessageKey(ctx context.Context, query *ent.MessageQuery, reference *string) error {
	if !strings.HasPrefix(*reference, "#") {
		return nil
	}
	key, err := query.Where(messageReferenceFilter(*reference)).Select(message.FieldKey).String(ctx)
	if err == nil {
		*reference = key
	}
	return err
}

type modelMessageReferences map[string]*ent.Message

func loadModelMessageReferences(ctx context.Context, messages *ent.MessageQuery, keys []string) (modelMessageReferences, error) {
	refs := make(modelMessageReferences)
	for batch := range slices.Chunk(keys, 200) {
		rows, err := messages.Clone().Where(message.KeyIn(batch...)).
			Select(message.FieldKey, message.FieldReferenceSequence, message.FieldChannelLabel, message.FieldChannelSource).All(ctx)
		if err != nil {
			return nil, err
		}
		for _, row := range rows {
			refs[row.Key] = row
		}
	}
	return refs, nil
}

func (refs modelMessageReferences) reference(key string) string {
	if row := refs[key]; row != nil {
		return messageReference(row)
	}
	return key
}

func (s *Service) modelMessageReferences(ctx context.Context, j job, messages []model.Message) (modelMessageReferences, error) {
	var keys, inherited []string
	for _, item := range messages {
		if header, _, ok := modelInputHeader(item); ok && header.id != "" {
			keys = append(keys, header.id)
			if j.kind == "ordinary" {
				inherited = append(inherited, header.id)
				keys = append(keys, j.conversation+":"+header.id)
			}
		}
	}
	query := s.DB.Message.Query().Where(message.ConversationIDEQ(j.conversation), message.HasConversationWith(conversation.AccountIDEQ(j.account)))
	refs, err := loadModelMessageReferences(ctx, query, keys)
	if err != nil {
		return nil, err
	}
	for _, key := range inherited {
		if row := refs[j.conversation+":"+key]; refs[key] == nil && row != nil {
			refs[key] = row
		}
	}
	return refs, nil
}

func modelInputHeader(item model.Message) (messageHeader, string, bool) {
	if item.Role != model.MessageRoleUser || len(item.Content) == 0 ||
		item.Metadata != nil && item.Metadata.Kind != "user" && item.Metadata.Kind != "steering" {
		return messageHeader{}, "", false
	}
	part, ok := model.AsMessagePart[model.TextPart](item.Content[0])
	if !ok {
		return messageHeader{}, "", false
	}
	return parseMessageHeader(part.Text)
}

func (refs modelMessageReferences) project(messages []model.Message) []model.Message {
	if refs == nil {
		return messages
	}
	var projected []model.Message
	for index, item := range messages {
		header, body, ok := modelInputHeader(item)
		if !ok {
			continue
		}
		row := refs[header.id]
		if header.id == "" || row == nil && header.event != "channel" {
			continue
		}
		if projected == nil {
			projected = slices.Clone(messages)
		}
		reference := ""
		if row != nil {
			reference = messageReference(row)
			header.channelLabel = row.ChannelLabel
			if row.ChannelSource != nil {
				header.source = row.ChannelSource
			}
		}
		header = header.forModel(reference)
		item.Content = slices.Clone(item.Content)
		part, _ := model.AsMessagePart[model.TextPart](item.Content[0])
		part.Text = header.prepend(body)
		item.Content[0] = part
		projected[index] = item
	}
	if projected == nil {
		return messages
	}
	return projected
}

func (header messageHeader) forModel(reference string) messageHeader {
	header.id, header.channel = reference, modelChannelReference(header.channel)
	if header.source == nil && header.event == "channel" {
		platform, _, _ := strings.Cut(header.channelLabel, "·")
		switch platform = strings.ToLower(strings.TrimSpace(platform)); platform {
		case "telegram", "wechat", "wecom":
			header.source = &wire.InboundSource{Platform: platform}
		}
	}
	return header
}

type messageSender struct {
	ID   string `json:"id,omitempty"`
	Name string `json:"name,omitempty"`
	Kind string `json:"kind,omitempty"`
}

func (header messageHeader) prepend(body string) string {
	return header.prependAt(body, header.zone)
}

func (header messageHeader) prependAt(body string, zone *time.Location) string {
	if header.channel == "" {
		return body
	}
	if zone == nil {
		zone = time.UTC
	}
	timestamp := time.UnixMilli(header.createdAt).In(zone).Format(time.RFC3339Nano)
	var output strings.Builder
	fmt.Fprintf(&output, "[channel=%s", header.channel)
	field, value := "message_id", header.id
	if header.inboxMessageID != "" {
		field, value = "inbox_message_id", header.inboxMessageID
	}
	if value != "" {
		messageID, _ := json.Marshal(value)
		fmt.Fprintf(&output, " %s=%s", field, messageID)
	}
	fmt.Fprintf(&output, " timestamp=%s", timestamp)
	if source := header.source; source != nil {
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
	fmt.Fprintf(&output, " event=%s]\n%s", header.event, body)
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

func parseMessageHeader(text string) (messageHeader, string, bool) {
	line, body, hasBody := strings.Cut(text, "\n")
	fields, hasPrefix := strings.CutPrefix(line, "[channel=")
	fields, hasSuffix := strings.CutSuffix(fields, "]")
	channel, fields, hasFields := strings.Cut(fields, " ")
	if !hasBody || !hasPrefix || !hasSuffix || !hasFields || channel == "" || strings.ContainsAny(channel, "\t\r") {
		return messageHeader{}, text, false
	}
	var header messageHeader
	field, rawID, _ := strings.Cut(fields, "=")
	if field == "message_id" || field == "inbox_message_id" {
		target := &header.id
		if field == "inbox_message_id" {
			target = &header.inboxMessageID
		}
		decoder := json.NewDecoder(strings.NewReader(rawID))
		if err := decoder.Decode(target); err != nil || *target == "" {
			return messageHeader{}, text, false
		}
		var ok bool
		fields, ok = strings.CutPrefix(rawID[decoder.InputOffset():], " ")
		if !ok {
			return messageHeader{}, text, false
		}
	}
	fields, ok := strings.CutPrefix(fields, "timestamp=")
	timestamp, tail, _ := strings.Cut(fields, " ")
	created, err := time.Parse(time.RFC3339Nano, timestamp)
	if !ok || err != nil {
		return messageHeader{}, text, false
	}
	header.channel, header.createdAt, header.zone = channel, created.UnixMilli(), created.Location()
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
			return messageHeader{}, text, false
		}
		source.SenderID, source.SenderName, source.SenderKind = sender.ID, sender.Name, sender.Kind
		tail, ok = strings.CutPrefix(fields[decoder.InputOffset():], " ")
		if !ok {
			return messageHeader{}, text, false
		}
	}
	if *source != (wire.InboundSource{}) {
		header.source = source
	}
	header.event, ok = strings.CutPrefix(tail, "event=")
	if !ok || header.event == "" || strings.ContainsAny(header.event, " \t\r") {
		return messageHeader{}, text, false
	}
	return header, body, true
}
