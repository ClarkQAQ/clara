package agent

import (
	"context"
	"crypto/sha256"
	"fmt"
	"strconv"
	"strings"

	ent "clara/ent/cloud"
	conv "clara/ent/cloud/conversation"
	"clara/ent/cloud/message"
	"clara/internal/composer"
	"clara/pkg/tool"
)

type SearchHit struct {
	ID, ConversationID, Title, TurnID, Role, Body, ReplyTo string
	ChannelID, ChannelLabel, DeliveryState                 string
	QuestionReplies                                        tool.QuestionReplies
	SourceAgentID, SourceName, QuestionQuote               string
	SendKey                                                string
	Attachment                                             *MessageAttachment
	ComposerContent                                        *composer.Content
	Sequence, CreatedAt                                    int64
}

func (s *Service) SearchMessages(ctx context.Context, account string, in ConversationSearch) ([]SearchHit, string, error) {
	term := strings.TrimSpace(in.Query)
	if err := checkInputBytes(len(term), s.Blobs.Limits().SearchBytes, "search"); err != nil {
		return nil, "", err
	}
	if term == "" {
		return nil, "", ErrInvalid
	}
	limit := in.Limit
	if limit <= 0 || limit > 50 {
		limit = 50
	}
	prefix := fmt.Sprintf("%x:", sha256.Sum256([]byte(account+"\x00"+term)))
	var before int64
	if in.Cursor != "" {
		value, ok := strings.CutPrefix(in.Cursor, prefix)
		var err error
		before, err = strconv.ParseInt(value, 10, 64)
		if !ok || err != nil || before <= 0 {
			return nil, "", ErrInvalid
		}
	}
	var rows []*ent.Message
	var next string
	err := s.DB.Read(ctx, func(tx *ent.Tx) error {
		query := tx.Message.Query().Where(searchableMessage(term),
			message.HasConversationWith(conv.AccountIDEQ(account), conv.TemporaryEQ(false)))
		if before != 0 {
			query.Where(message.IDLT(before))
		}
		var err error
		rows, err = query.WithConversation().Order(ent.Desc(message.FieldID)).Limit(limit + 1).All(ctx)
		if err != nil {
			return err
		}
		if len(rows) > limit {
			rows = rows[:limit]
			next = prefix + strconv.FormatInt(rows[limit-1].ID, 10)
		}
		return RestoreComposerContent(ctx, tx.Client(), rows)
	})
	if err != nil {
		return nil, "", err
	}
	hits := make([]SearchHit, 0, len(rows))
	for _, row := range rows {
		hit, err := messageSearchHit(row, row.Edges.Conversation.Title)
		if err != nil {
			return nil, "", err
		}
		hits = append(hits, hit)
	}
	return hits, next, nil
}

func messageSearchHit(row *ent.Message, title string) (SearchHit, error) {
	file, err := MessageFile(row)
	if err != nil {
		return SearchHit{}, err
	}
	return SearchHit{
		ID: row.Key, ConversationID: row.ConversationID, Title: title,
		TurnID: row.TurnID, Role: row.Role, Body: VisibleMessageText(row), ReplyTo: row.ReplyTo, ComposerContent: row.ComposerContent,
		ChannelID: row.ChannelID, ChannelLabel: row.ChannelLabel, DeliveryState: row.DeliveryState,
		SourceAgentID: row.SourceAgentID, SourceName: row.SourceName, QuestionQuote: row.QuestionQuote, QuestionReplies: row.QuestionReplies,
		SendKey: row.SendKey, Attachment: file,
		Sequence: row.ID, CreatedAt: row.CreatedAt,
	}, nil
}
