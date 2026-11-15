package agent

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"strings"

	"clara-cloud/internal/agent/prompts"
	"clara-cloud/internal/agentfs"
	"clara-cloud/internal/db/query"
	"clara-code/pkg/tool"
)

const (
	defaultMessageSearchLimit = 10
	maxMessageSearchLimit     = 30
)

var messageSearchDescription = prompts.MustRender("tool-message_search", struct{ DefaultLimit, MaxLimit int }{
	DefaultLimit: defaultMessageSearchLimit, MaxLimit: maxMessageSearchLimit,
})

type MessageSearch struct {
	Query   string `json:"query,omitempty"`
	Term    string `json:"term,omitempty"`
	Scope   string `json:"scope,omitempty"`
	Owner   string `json:"owner_id,omitempty"`
	Channel string `json:"channel,omitempty"`
	Message string `json:"message_id,omitempty"`
	Around  int64  `json:"around_seq,omitempty"`
	Before  int64  `json:"before_seq,omitempty"`
	After   int64  `json:"after_seq,omitempty"`
	Offset  int    `json:"offset,omitempty"`
	Limit   int    `json:"limit,omitempty"`
}

type RecalledMessage struct {
	ID           string                    `json:"id"`
	Owner        string                    `json:"owner_id"`
	Sequence     int64                     `json:"sequence"`
	Role         string                    `json:"role"`
	Channel      string                    `json:"channel"`
	ChannelLabel string                    `json:"channel_label"`
	Text         string                    `json:"text"`
	ReplyTo      string                    `json:"reply_to,omitempty"`
	Attachments  []MessageAttachment       `json:"attachments,omitempty"`
	Reactions    *RecalledMessageReactions `json:"reactions,omitempty"`
	CreatedAt    int64                     `json:"created_at"`
	NextOffset   int                       `json:"next_offset,omitempty"`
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
	var page SearchPage
	if in.Scope == "" {
		in.Scope = "current"
	}
	if in.Scope != "current" && in.Scope != "all" || in.Offset < 0 || in.Before < 0 || in.After < 0 || in.Around < 0 {
		return page, ErrInvalid
	}
	if in.Offset > 0 && in.Message == "" {
		return page, ErrInvalid
	}
	windows := 0
	for _, v := range []int64{in.Before, in.After, in.Around} {
		if v > 0 {
			windows++
		}
	}
	if windows > 1 {
		return page, ErrInvalid
	}
	if in.Owner == "" && in.Scope == "current" {
		in.Owner = current
	}
	if in.Scope == "current" && in.Owner == "" {
		return page, ErrInvalid
	}
	if in.Limit <= 0 {
		in.Limit = defaultMessageSearchLimit
	}
	in.Limit = min(in.Limit, maxMessageSearchLimit)
	if in.Query == "" {
		in.Query = in.Term
	}
	if len(in.Query) > 1024 {
		return page, ErrInvalid
	}
	var rows []query.Message
	var reactions map[string]*RecalledMessageReactions
	var root string
	err := s.DB.Transaction(ctx, func(tx *sql.Tx) error {
		q := query.New(tx)
		scope := ""
		if current != "" {
			conversation, err := q.Conversation(ctx, query.ConversationParams{AccountID: account, ID: current})
			if errors.Is(err, sql.ErrNoRows) {
				return nil
			}
			if err != nil {
				return err
			}
			project, err := readProject(ctx, q, account, conversation.GroupID)
			if err != nil {
				return err
			}
			root = workspaceRoot(project)
			scope, err = q.ConversationMemoryScope(ctx, query.ConversationMemoryScopeParams{AccountID: account, ID: current})
			if err != nil {
				return err
			}
		}
		var err error
		rows, err = recallRows(ctx, q, account, scope, in)
		if err != nil {
			return err
		}
		reactions, err = recallMessageReactions(ctx, q, rows)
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
			ID: row.ID, Owner: row.ConversationID, Sequence: row.Sequence, Role: row.Role,
			Channel: row.ChannelID, ChannelLabel: row.ChannelLabel, ReplyTo: row.ReplyTo, CreatedAt: row.CreatedAt,
			Reactions: reactions[row.ID],
		}
		item.Attachments, err = decodeVisibleAttachments(row.Attachments, root)
		if err != nil {
			return page, err
		}
		if row.Role == "attachment" {
			var file attachment
			if err := json.Unmarshal([]byte(row.Body), &file); err != nil {
				continue
			}
			name, allowed := agentfs.SpacePath(root, file.Path)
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
				for _, file := range item.Attachments {
					text += " " + file.Path + " " + file.Name
				}
				if !strings.Contains(strings.ToLower(text), keyword) {
					continue
				}
			}
		}
		for i := range item.Attachments {
			item.Attachments[i].Path = agentfs.SpaceRoot + item.Attachments[i].Path
		}
		chars := []rune(row.Body)
		if in.Offset > len(chars) {
			return page, ErrInvalid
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

func recallMessageReactions(ctx context.Context, q *query.Queries, rows []query.Message) (map[string]*RecalledMessageReactions, error) {
	var ids []string
	for _, row := range rows {
		if row.ChannelID == "web" && (row.Role == "user" || row.Role == "assistant") {
			ids = append(ids, row.ID)
		}
	}
	if len(ids) == 0 {
		return nil, nil
	}
	raw, err := json.Marshal(ids)
	if err != nil {
		return nil, err
	}
	values, err := q.ClaraTimelineReactions(ctx, query.ClaraTimelineReactionsParams{
		MessageIds: string(raw), ReactionsAfter: -1,
	})
	if err != nil {
		return nil, err
	}
	reactions := make(map[string]*RecalledMessageReactions, len(values))
	for _, value := range values {
		if value.UserEmoji != "" || value.ClaraEmoji != "" {
			reactions[value.MessageID] = &RecalledMessageReactions{UserEmoji: value.UserEmoji, ClaraEmoji: value.ClaraEmoji}
		}
	}
	return reactions, nil
}

func recallRows(ctx context.Context, q *query.Queries, account, scope string, in MessageSearch) ([]query.Message, error) {
	keyword := strings.TrimSpace(in.Query)
	size := int64(in.Limit + 1)
	switch {
	case in.Message != "":
		row, err := q.RecallMessageByID(ctx, query.RecallMessageByIDParams{
			MessageID: in.Message, AccountID: account, MemoryScope: scope, OwnerID: in.Owner, ChannelID: in.Channel,
			Keyword: keyword, BeforeSeq: in.Before, AfterSeq: in.After,
		})
		if errors.Is(err, sql.ErrNoRows) {
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
		return []query.Message{row}, nil
	case in.Around > 0:
		return q.RecallMessagesAround(ctx, query.RecallMessagesAroundParams{
			AccountID: account, MemoryScope: scope, OwnerID: in.Owner, ChannelID: in.Channel, Keyword: keyword, AroundSeq: in.Around, PageSize: size,
		})
	case in.Owner != "" && in.Channel != "" && in.After > 0:
		return q.RecallOwnerChannelMessagesAfter(ctx, query.RecallOwnerChannelMessagesAfterParams{
			OwnerID: in.Owner, AccountID: account, MemoryScope: scope, ChannelID: in.Channel, Keyword: keyword, AfterSeq: in.After, PageSize: size,
		})
	case in.Owner != "" && in.Channel != "":
		return q.RecallOwnerChannelMessagesBefore(ctx, query.RecallOwnerChannelMessagesBeforeParams{
			OwnerID: in.Owner, AccountID: account, MemoryScope: scope, ChannelID: in.Channel, Keyword: keyword, BeforeSeq: in.Before, PageSize: size,
		})
	case in.Owner != "" && in.After > 0:
		return q.RecallOwnerMessagesAfter(ctx, query.RecallOwnerMessagesAfterParams{
			OwnerID: in.Owner, AccountID: account, MemoryScope: scope, Keyword: keyword, AfterSeq: in.After, PageSize: size,
		})
	case in.Owner != "":
		return q.RecallOwnerMessagesBefore(ctx, query.RecallOwnerMessagesBeforeParams{
			OwnerID: in.Owner, AccountID: account, MemoryScope: scope, Keyword: keyword, BeforeSeq: in.Before, PageSize: size,
		})
	case in.After > 0:
		return q.RecallMessagesAfter(ctx, query.RecallMessagesAfterParams{
			AccountID: account, MemoryScope: scope, ChannelID: in.Channel, Keyword: keyword, AfterSeq: in.After, PageSize: size,
		})
	default:
		return q.RecallMessagesBefore(ctx, query.RecallMessagesBeforeParams{
			AccountID: account, MemoryScope: scope, ChannelID: in.Channel, Keyword: keyword, BeforeSeq: in.Before, PageSize: size,
		})
	}
}

func (s *Service) searchTool(account, current string) tool.Tool {
	return tool.Func(tool.Definition{Name: "message_search", Description: messageSearchDescription, Effects: []tool.Effect{tool.EffectRead}, ParallelSafe: true}, func(ctx context.Context, in MessageSearch) (tool.Result, error) {
		page, err := s.Recall(ctx, account, current, in)
		if err != nil {
			return tool.Result{}, err
		}
		return resultJSON(page)
	})
}
