// Package messaging exposes the personal assistant's mailbox views.
package messaging

import (
	"context"
	"encoding/json"
	"strings"

	ent "clara/ent/cloud"
	am "clara/ent/cloud/automationmessage"
	ar "clara/ent/cloud/automationrun"
	"clara/ent/cloud/conversation"
	m "clara/ent/cloud/message"
	"clara/ent/cloud/predicate"
	automations "clara/internal/selected/automation/cloud"
	"clara/pkg/tool"
)

type inboxQuery struct {
	Query  string `json:"query,omitempty"`
	Source string `json:"source,omitempty" enum:"manual,imap,http"`
	Read   *bool  `json:"read,omitempty"`
	Before int64  `json:"before,omitempty" minimum:"0"`
}
type received struct {
	ID      string `json:"message_id"`
	Source  string `json:"source"`
	Sender  string `json:"sender"`
	Subject string `json:"subject"`
	Topic   string `json:"topic"`
	Summary string `json:"summary"`
	Read    bool   `json:"read"`
}
type outboxQuery struct {
	Query     string `json:"query,omitempty"`
	Channel   string `json:"channel,omitempty"`
	Recipient string `json:"recipient,omitempty" description:"Recipient name or channel ID."`
	Status    string `json:"status,omitempty"`
	Before    int64  `json:"before,omitempty" minimum:"0"`
}
type sent struct {
	ID          string          `json:"message_id"`
	Channel     string          `json:"channel"`
	Recipient   string          `json:"recipient"`
	Status      string          `json:"status"`
	Created     int64           `json:"created_at"`
	Text        string          `json:"text"`
	Attachments json.RawMessage `json:"attachments,omitempty"`
	ReplyTo     string          `json:"reply_to,omitempty"`
}
type page[T any] struct {
	Messages []T   `json:"messages"`
	Next     int64 `json:"next_before,omitempty"`
}

// References use the same public identifiers and attachment batches as send.
type References struct {
	Message     func(*ent.Message) string
	Match       func(string) predicate.Message
	Channel     func(string) string
	Attachments func(context.Context, *ent.Client, *ent.Message) (json.RawMessage, error)
}

func Tools(client *ent.Client, account, owner string, pageSize int, refs References) []tool.Tool {
	sentMessage := func(row *ent.Message) sent {
		return sent{ID: refs.Message(row), Channel: refs.Channel(row.ChannelID), Recipient: row.ChannelLabel,
			Status: row.DeliveryState, Created: row.CreatedAt, Text: row.Body}
	}
	messages := func() *ent.MessageQuery {
		return client.Message.Query().Where(m.ConversationIDEQ(owner), m.HasConversationWith(conversation.AccountIDEQ(account), conversation.KindEQ("clara")))
	}
	outbox := func() *ent.MessageQuery {
		return messages().Where(m.RoleEQ("assistant"), m.DeliveryStateNEQ(""), m.SendKeyEQ(""))
	}
	channelID := func(ctx context.Context, id string) (string, error) {
		if !strings.HasPrefix(id, "ch_") {
			return id, nil
		}
		keys, err := outbox().Unique(true).Select(m.FieldChannelID).Strings(ctx)
		if err != nil {
			return "", err
		}
		for _, key := range keys {
			if refs.Channel(key) == id {
				return key, nil
			}
		}
		return id, nil
	}
	return []tool.Tool{
		tool.Func(tool.Definition{Name: "clara__inbox__list", Description: "Search inbox by subject, sender, topic or body. Use before=next_before for more. Listing preserves unread state.", Effects: []tool.Effect{tool.EffectRead}, OutputSchema: tool.ResultSchema[page[received]]()}, func(ctx context.Context, in inboxQuery) (tool.Result, error) {
			q := client.AutomationMessage.Query().Where(am.DeletedAtEQ(0), am.HasRunWith(ar.AccountIDEQ(account)))
			if in.Read != nil {
				q.Where(am.ReadByClaraEQ(*in.Read))
			}
			if in.Before > 0 {
				q.Where(am.IDLT(in.Before))
			}
			if in.Query != "" {
				q.Where(am.Or(am.SenderContainsFold(in.Query), am.SubjectContainsFold(in.Query), am.TopicContainsFold(in.Query), am.BodyContainsFold(in.Query), am.RawJSONContainsFold(in.Query)))
			}
			switch in.Source {
			case "imap", "manual":
				q.Where(am.SourceKeyHasPrefix(in.Source + ":"))
			case "http":
				q.Where(am.Not(am.Or(am.SourceKeyHasPrefix("imap:"), am.SourceKeyHasPrefix("manual:"))))
			}
			rows, err := q.Order(ent.Desc(am.FieldID)).Limit(pageSize + 1).All(ctx)
			if err != nil {
				return tool.Result{}, err
			}
			out := page[received]{Messages: []received{}}
			if len(rows) > pageSize {
				out.Next = rows[pageSize-1].ID
				rows = rows[:pageSize]
			}
			for _, r := range rows {
				text := strings.TrimSpace(r.Body)
				if text == "" {
					text = strings.TrimSpace(r.RawJSON)
				}
				summary, _, _ := strings.Cut(text, "\n")
				out.Messages = append(out.Messages, received{r.RunID, automations.InboxSource(r.SourceKey), r.Sender, r.Subject, r.Topic, summary, r.ReadByClara})
			}
			return tool.JSONResult(out)
		}),
		tool.Func(tool.Definition{Name: "clara__outbox__list", Description: "Search sent messages by text, channel, recipient or delivery state. Pass next_before as before.", Effects: []tool.Effect{tool.EffectRead}, OutputSchema: tool.ResultSchema[page[sent]]()}, func(ctx context.Context, in outboxQuery) (tool.Result, error) {
			q := outbox()
			if in.Query != "" {
				q.Where(m.Or(m.BodyContainsFold(in.Query), m.ChannelLabelContainsFold(in.Query)))
			}
			if in.Channel != "" {
				channel, err := channelID(ctx, in.Channel)
				if err != nil {
					return tool.Result{}, err
				}
				q.Where(m.ChannelIDEQ(channel))
			}
			if in.Recipient != "" {
				channel, err := channelID(ctx, in.Recipient)
				if err != nil {
					return tool.Result{}, err
				}
				q.Where(m.Or(m.ChannelLabelContainsFold(in.Recipient), m.ChannelIDEQ(channel)))
			}
			if in.Status != "" {
				q.Where(m.DeliveryStateEQ(in.Status))
			}
			if in.Before > 0 {
				q.Where(m.IDLT(in.Before))
			}
			rows, err := q.Order(ent.Desc(m.FieldID)).Limit(pageSize + 1).All(ctx)
			if err != nil {
				return tool.Result{}, err
			}
			out := page[sent]{Messages: []sent{}}
			if len(rows) > pageSize {
				out.Next = rows[pageSize-1].ID
				rows = rows[:pageSize]
			}
			for _, r := range rows {
				out.Messages = append(out.Messages, sentMessage(r))
			}
			return tool.JSONResult(out)
		}),
		tool.Func(tool.Definition{Name: "clara__outbox__read", Description: "Read a sent message with attachments, channel, timestamp and delivery state by message_id from outbox list.", Effects: []tool.Effect{tool.EffectRead}, OutputSchema: tool.ResultSchema[sent]()}, func(ctx context.Context, in struct {
			ID string `json:"message_id"`
		}) (tool.Result, error) {
			row, err := outbox().Where(refs.Match(in.ID)).Only(ctx)
			if ent.IsNotFound(err) {
				return tool.ErrorResult("Outbox message unavailable."), nil
			}
			if err != nil {
				return tool.Result{}, err
			}
			item := sentMessage(row)
			item.Attachments, err = refs.Attachments(ctx, client, row)
			if err != nil {
				return tool.Result{}, err
			}
			if row.ReplyTo != "" {
				replied, err := messages().Where(m.KeyEQ(row.ReplyTo)).Only(ctx)
				if err != nil && !ent.IsNotFound(err) {
					return tool.Result{}, err
				}
				if replied != nil {
					item.ReplyTo = refs.Message(replied)
				}
			}
			return tool.JSONResult(item)
		}),
	}
}
