package search

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	ent "clara/ent/cloud"
	"clara/ent/cloud/claramessagereaction"
	"clara/ent/cloud/conversation"
	"clara/ent/cloud/event"
	"clara/ent/cloud/message"
	"clara/ent/cloud/predicate"
	"clara/internal/selected/channels/cloud/wire"
	chats "clara/internal/selected/chat/cloud"
	chatlog "clara/internal/selected/chat/cloud/history"
	"clara/internal/selected/chat/cloud/host"
	"clara/internal/selected/chat/cloud/prompts"
	turnstate "clara/internal/selected/chat/cloud/turn"
	"clara/internal/selected/storage/cloud"
	"clara/internal/selected/storage/cloud/agentfs"
	store "clara/internal/store/cloud"
	entsql "entgo.io/ent/dialect/sql"
)

const (
	defaultMessageSearchLimit = 10
	maxMessageSearchLimit     = 30
)

var MessageSearchDescription = prompts.MustRender("tool-clara__context__list", struct{ DefaultLimit, MaxLimit int }{
	DefaultLimit: defaultMessageSearchLimit, MaxLimit: maxMessageSearchLimit,
})

type MessageSearch struct {
	Query                  string `json:"query,omitempty"`
	Term                   string `json:"term,omitempty" description:"Alias used only when query is absent."`
	Scope                  string `json:"scope,omitempty" enum:"current,all"`
	Owner                  string `json:"owner_id,omitempty"`
	Channel                string `json:"channel,omitempty"`
	Message                string `json:"message_id,omitempty"`
	Around                 int64  `json:"around_seq,omitempty" minimum:"0" description:"Omit before_seq and after_seq when reading around a message."`
	Before                 int64  `json:"before_seq,omitempty" minimum:"0" description:"Exclusive upper bound. Omit around_seq."`
	After                  int64  `json:"after_seq,omitempty" minimum:"0" description:"Exclusive lower bound. Omit around_seq."`
	Feedback               string `json:"feedback,omitempty" enum:"rated,positive,negative,cleared,changed"`
	FeedbackBeforeRevision int64  `json:"feedback_before_revision,omitempty" minimum:"0" description:"Exclusive upper bound, greater than feedback_after_revision."`
	FeedbackAfterRevision  int64  `json:"feedback_after_revision,omitempty" minimum:"0"`
	Offset                 int    `json:"offset,omitempty" minimum:"0" description:"Use next_offset with the same message_id."`
	QuoteOffset            int    `json:"quote_offset,omitempty" minimum:"0" description:"Use next_quote_offset with the same message_id."`
	Limit                  int    `json:"limit,omitempty" description:"Page size, default 10, capped at 30."`
}

type RecalledMessage struct {
	ID                string                     `json:"id"`
	Owner             string                     `json:"owner_id"`
	Sequence          int64                      `json:"sequence"`
	Role              string                     `json:"role"`
	Channel           string                     `json:"channel"`
	ChannelLabel      string                     `json:"channel_label"`
	ChannelSource     *wire.InboundSource        `json:"channel_source,omitempty"`
	Text              string                     `json:"text"`
	ReplyTo           string                     `json:"reply_to,omitempty"`
	Attachment        *chatlog.MessageAttachment `json:"attachment,omitempty"`
	SendKey           string                     `json:"send_key,omitempty"`
	Reactions         *RecalledMessageReactions  `json:"reactions,omitempty"`
	Feedback          string                     `json:"feedback,omitempty"`
	FeedbackRevision  int64                      `json:"feedback_revision,omitempty"`
	FeedbackUpdatedAt int64                      `json:"feedback_updated_at,omitempty"`
	CreatedAt         int64                      `json:"created_at"`
	NextOffset        int                        `json:"next_offset,omitempty"`
	NextQuoteOffset   int                        `json:"next_quote_offset,omitempty"`
}

type RecalledMessageReactions struct {
	UserEmoji  string `json:"user_emoji,omitempty"`
	ClaraEmoji string `json:"clara_emoji,omitempty"`
}

type SearchPage struct {
	Messages []RecalledMessage `json:"messages"`
	HasMore  bool              `json:"has_more"`
}

func (s *Service) Recall(ctx context.Context, account, current string, in MessageSearch) (SearchPage, error) {
	return s.RecallWithReferences(ctx, account, current, in, false)
}

func (s *Service) RecallWithReferences(ctx context.Context, account, current string, in MessageSearch, modelRefs bool) (SearchPage, error) {
	var page SearchPage
	in.Scope = cmp.Or(in.Scope, "current")
	if in.Scope != "current" && in.Scope != "all" {
		return page, fmt.Errorf("%w: scope must be current or all", host.ErrInvalid)
	}
	if in.Offset < 0 || in.QuoteOffset < 0 || in.Before < 0 || in.After < 0 || in.Around < 0 {
		return page, fmt.Errorf("%w: offset, quote_offset and sequence numbers cannot be negative", host.ErrInvalid)
	}
	if (in.Offset > 0 || in.QuoteOffset > 0) && in.Message == "" {
		return page, fmt.Errorf("%w: offset and quote_offset require message_id", host.ErrInvalid)
	}
	switch in.Feedback {
	case "", "rated", "positive", "negative", "cleared", "changed":
	default:
		return page, fmt.Errorf("%w: feedback must be rated, positive, negative, cleared or changed", host.ErrInvalid)
	}
	if in.FeedbackAfterRevision < 0 || in.FeedbackBeforeRevision < 0 ||
		(in.FeedbackBeforeRevision > 0 && in.FeedbackAfterRevision >= in.FeedbackBeforeRevision) {
		return page, fmt.Errorf("%w: feedback revisions must be nonnegative and feedback_after_revision must precede feedback_before_revision", host.ErrInvalid)
	}
	if in.Around > 0 && (in.Before > 0 || in.After > 0) {
		return page, fmt.Errorf("%w: around_seq cannot be used with before_seq or after_seq", host.ErrInvalid)
	}
	if in.Before > 0 && in.After >= in.Before {
		return page, fmt.Errorf("%w: after_seq must precede before_seq", host.ErrInvalid)
	}
	if in.Owner == "" && in.Scope == "current" {
		in.Owner = current
	}
	if in.Scope == "current" && in.Owner == "" {
		return page, fmt.Errorf("%w: provide owner_id or use scope=all when there is no current conversation", host.ErrInvalid)
	}
	if in.Limit <= 0 {
		in.Limit = defaultMessageSearchLimit
	}
	in.Limit = min(in.Limit, maxMessageSearchLimit)
	in.Query = cmp.Or(in.Query, in.Term)
	if err := chatlog.CheckInputBytes(len(in.Query), s.Blobs.Limits().SearchBytes, "search"); err != nil {
		return page, err
	}
	var rows []*ent.Message
	var reactions map[string]*RecalledMessageReactions
	var feedbackDates map[int64]int64
	var references chatlog.ModelMessageReferences
	var root string
	err := s.DB.Read(ctx, func(tx *ent.Tx) error {
		client := tx.Client()
		scope := ""
		var temporary bool
		if current != "" {
			chat, err := tx.Conversation.Query().Where(conversation.AccountIDEQ(account), conversation.IDEQ(current)).Only(ctx)
			if ent.IsNotFound(err) {
				return nil
			}
			if err != nil {
				return err
			}
			project, err := turnstate.ReadProject(ctx, client, account, chat.GroupID)
			if err != nil {
				return err
			}
			root = turnstate.WorkspaceRoot(project)
			temporary = chat.Temporary
			if temporary {
				scope = chat.ID
			}
		}
		var err error
		rows, err = recallRows(ctx, client, account, scope, temporary, in, modelRefs)
		if err != nil {
			return err
		}
		if modelRefs {
			var keys, owners []string
			for _, row := range rows {
				keys = append(keys, row.ReplyTo, row.SendKey)
				owners = append(owners, row.ConversationID)
			}
			query := client.Message.Query().Where(message.ConversationIDIn(owners...),
				message.HasConversationWith(conversation.AccountIDEQ(account), conversation.TemporaryEQ(temporary)))
			references, err = chatlog.LoadModelMessageReferences(ctx, query, keys)
			if err != nil {
				return err
			}
		}
		reactions, err = recallMessageReactions(ctx, client, rows)
		if err != nil {
			return err
		}
		feedbackDates, err = recallFeedbackDates(ctx, client, rows)
		return err
	})
	if err != nil {
		return page, err
	}
	budget := 32768
	for _, row := range rows {
		if len(page.Messages) >= in.Limit || budget <= 0 {
			page.HasMore = true
			break
		}
		item := RecalledMessage{
			ID: row.Key, Owner: row.ConversationID, Sequence: row.ID, Role: row.Role,
			Channel: row.ChannelID, ChannelLabel: row.ChannelLabel, ChannelSource: row.ChannelSource, ReplyTo: row.ReplyTo, CreatedAt: row.CreatedAt,
			Reactions: reactions[row.Key],
			SendKey:   row.SendKey,
		}
		switch row.Feedback {
		case chats.FeedbackPositive:
			item.Feedback = "positive"
		case chats.FeedbackNegative:
			item.Feedback = "negative"
		case chats.FeedbackNone:
			if row.FeedbackRevision > 0 {
				item.Feedback = "cleared"
			}
		}
		item.FeedbackRevision = row.FeedbackRevision
		item.FeedbackUpdatedAt = feedbackDates[row.FeedbackRevision]
		if modelRefs {
			item.ID, item.Channel = chatlog.MessageReference(row), chatlog.ModelChannelReference(row.ChannelID)
			item.ReplyTo, item.SendKey = references.Reference(item.ReplyTo), references.Reference(item.SendKey)
		}
		file, err := chatlog.MessageFile(row)
		if err != nil {
			return page, err
		}
		if file != nil {
			if !blob.IsConversationFilePath(file.Path) {
				file.Path = agentfs.MountRoot + file.Path
			}
			file.SourcePath = ""
			item.Attachment = file
		} else if row.Role == "attachment" {
			var file chatlog.Attachment
			if err := json.Unmarshal([]byte(row.Body), &file); err != nil {
				continue
			}
			name, allowed := agentfs.SpacePath("", file.Path)
			if !allowed {
				continue
			}
			file.Path = name
			raw, err := json.Marshal(file)
			if err != nil {
				return page, err
			}
			row.Body = string(raw)
		}
		if root != "" {
			if keyword := strings.ToLower(strings.TrimSpace(in.Query)); keyword != "" {
				text := row.Body
				if item.Attachment != nil {
					text += " " + item.Attachment.Path + " " + item.Attachment.Name
				}
				if !strings.Contains(strings.ToLower(text), keyword) {
					continue
				}
			}
		}
		chars := []rune(chatlog.VisibleMessageText(row))
		if in.Offset > len(chars) {
			return page, host.ErrInvalid
		}
		if item.ChannelSource != nil {
			source := *item.ChannelSource
			quote := []rune(source.QuotedText)
			if in.QuoteOffset > len(quote) {
				return page, host.ErrInvalid
			}
			if budget < 2 && len(quote) > in.QuoteOffset && len(chars) > in.Offset {
				page.HasMore = true
				break
			}
			remaining := budget
			if in.Offset < len(chars) {
				remaining--
			}
			end := min(len(quote), in.QuoteOffset+min(8192, remaining))
			source.QuotedText = string(quote[in.QuoteOffset:end])
			item.ChannelSource = &source
			budget -= end - in.QuoteOffset
			if end < len(quote) {
				item.NextQuoteOffset = end
			}
		} else if in.QuoteOffset != 0 {
			return page, host.ErrInvalid
		}
		end := min(len(chars), in.Offset+min(8192, budget))
		item.Text = string(chars[in.Offset:end])
		budget -= end - in.Offset
		if end < len(chars) {
			item.NextOffset = end
		}
		page.Messages = append(page.Messages, item)
	}
	if in.Around > 0 {
		slices.SortFunc(page.Messages, func(a, b RecalledMessage) int { return cmp.Compare(a.Sequence, b.Sequence) })
	}
	return page, nil
}

func recallMessageReactions(ctx context.Context, client *ent.Client, rows []*ent.Message) (map[string]*RecalledMessageReactions, error) {
	keys := make(map[int64]string, len(rows))
	var ids []int64
	for _, row := range rows {
		if row.ChannelID == "web" && (row.Role == "user" || row.Role == "assistant") {
			keys[row.ID] = row.Key
			ids = append(ids, row.ID)
		}
	}
	if len(ids) == 0 {
		return nil, nil
	}
	values, err := client.ClaraMessageReaction.Query().Where(claramessagereaction.MessageIDIn(ids...)).All(ctx)
	if err != nil {
		return nil, err
	}
	reactions := make(map[string]*RecalledMessageReactions, len(values))
	for _, value := range values {
		if value.UserEmoji != "" || value.ClaraEmoji != "" {
			reactions[keys[value.MessageID]] = &RecalledMessageReactions{UserEmoji: value.UserEmoji, ClaraEmoji: value.ClaraEmoji}
		}
	}
	return reactions, nil
}

func recallFeedbackDates(ctx context.Context, client *ent.Client, rows []*ent.Message) (map[int64]int64, error) {
	var revisions []int64
	for _, row := range rows {
		if row.FeedbackRevision > 0 {
			revisions = append(revisions, row.FeedbackRevision)
		}
	}
	if len(revisions) == 0 {
		return nil, nil
	}
	events, err := client.Event.Query().Where(event.IDIn(revisions...), event.KindEQ("feedback")).
		Select(event.FieldID, event.FieldCreatedAt).All(ctx)
	if err != nil {
		return nil, err
	}
	dates := make(map[int64]int64, len(events))
	for _, event := range events {
		dates[event.ID] = event.CreatedAt
	}
	return dates, nil
}

func visibleSearchAttachment() predicate.Message {
	return message.Or(message.AttachmentIsNil(), store.WithoutUndeliveredSubmission())
}

func recallRows(ctx context.Context, client *ent.Client, account, scope string, temporary bool, in MessageSearch, modelRefs bool) ([]*ent.Message, error) {
	query := client.Conversation.Query().Where(conversation.AccountIDEQ(account), conversation.TemporaryEQ(temporary))
	if scope != "" {
		query.Where(conversation.IDEQ(scope))
	}
	rows := query.QueryMessages().Where(message.RoleIn("user", "assistant", "clara", "channel", "attachment"), visibleSearchAttachment())
	if in.Owner != "" {
		rows.Where(message.ConversationIDEQ(in.Owner))
	}
	if in.Channel != "" {
		if modelRefs && strings.HasPrefix(in.Channel, "ch_") {
			channels, err := rows.Clone().Unique(true).Select(message.FieldChannelID).Strings(ctx)
			if err != nil {
				return nil, err
			}
			in.Channel, err = chatlog.ChannelReferenceMatch(in.Channel, channels)
			if err != nil || in.Channel == "" {
				return nil, err
			}
		}
		rows.Where(message.ChannelIDEQ(in.Channel))
	}
	if keyword := strings.TrimSpace(in.Query); keyword != "" {
		rows.Where(messageSearchMatch(keyword))
	}
	if in.Before > 0 {
		rows.Where(message.IDLT(in.Before))
	}
	if in.After > 0 {
		rows.Where(message.IDGT(in.After))
	}
	switch in.Feedback {
	case "rated":
		rows.Where(message.FeedbackIn(chats.FeedbackPositive, chats.FeedbackNegative))
	case "positive":
		rows.Where(message.FeedbackEQ(chats.FeedbackPositive))
	case "negative":
		rows.Where(message.FeedbackEQ(chats.FeedbackNegative))
	case "cleared":
		rows.Where(message.FeedbackEQ(chats.FeedbackNone), message.FeedbackRevisionGT(0))
	case "changed":
		rows.Where(message.FeedbackRevisionGT(0))
	}
	if in.FeedbackBeforeRevision > 0 {
		rows.Where(message.FeedbackRevisionGT(0), message.FeedbackRevisionLT(in.FeedbackBeforeRevision))
	}
	if in.FeedbackAfterRevision > 0 {
		rows.Where(message.FeedbackRevisionGT(in.FeedbackAfterRevision))
	}
	if in.Message != "" {
		if modelRefs {
			return rows.Where(chatlog.MessageReferenceFilter(in.Message)).All(ctx)
		}
		return rows.Where(message.KeyEQ(in.Message)).All(ctx)
	}
	switch {
	case in.Around > 0:
		rows.Order(func(m *entsql.Selector) {
			m.OrderExpr(entsql.ExprFunc(func(b *entsql.Builder) {
				b.WriteString("ABS(").Ident(m.C(message.FieldID)).WriteString(" - ").Arg(in.Around).WriteByte(')')
			})).OrderBy(m.C(message.FieldID))
		})
		// The conversation traversal yields unique messages through a single FK.
		rows.Unique(false)
	case in.FeedbackAfterRevision > 0:
		rows.Order(message.ByFeedbackRevision(), message.ByID())
	case in.Feedback != "" || in.FeedbackBeforeRevision > 0:
		rows.Order(message.ByFeedbackRevision(entsql.OrderDesc()), message.ByID(entsql.OrderDesc()))
	case in.After > 0:
		rows.Order(message.ByID())
	default:
		rows.Order(message.ByID(entsql.OrderDesc()))
	}
	return rows.Limit(in.Limit + 1).All(ctx)
}

var searchEscape = strings.NewReplacer("!", "!!", "%", "!%", "_", "!_")

func messageSearchMatch(keyword string) predicate.Message {
	pattern := "%" + searchEscape.Replace(keyword) + "%"
	return func(m *entsql.Selector) {
		m.Where(entsql.P(func(b *entsql.Builder) {
			b.WriteString("LOWER(").Ident(m.C(message.FieldBody)).WriteString(" || ' ' || COALESCE(CAST(").
				Ident(m.C(message.FieldAttachment)).WriteString(" AS TEXT), '')) LIKE LOWER(").
				Arg(pattern).WriteString(") ESCAPE '!'")
		}))
	}
}
