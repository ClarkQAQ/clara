package workspace

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"

	ent "clara/ent/cloud"
	"clara/ent/cloud/agentcontextrunusage"
	"clara/ent/cloud/conversation"
	"clara/ent/cloud/message"
	"clara/ent/cloud/run"
	"clara/ent/cloud/submission"
	chatlog "clara/internal/selected/chat/cloud/history"
	"clara/pkg/model"
	entsql "entgo.io/ent/dialect/sql"
)

func RequireSharedMemory(ctx context.Context, client *ent.Client, account, id string) error {
	_, err := client.Conversation.Query().Where(
		conversation.AccountIDEQ(account), conversation.IDEQ(id), conversation.TemporaryEQ(false),
	).OnlyID(ctx)
	return err
}

func (s *Service) RebuildHistory(ctx context.Context, tx *ent.Tx, query *ent.MessageQuery, id, root string) ([]model.Message, error) {
	const batch = 200
	limits := s.Blobs.Limits()
	var history []model.Message
	var before int64
	bytes := 0
batches:
	for {
		page := query.Clone().Order(message.ByID(entsql.OrderDesc())).Limit(batch)
		if before > 0 {
			page.Where(message.IDLT(before))
		}
		rows, err := page.All(ctx)
		if err != nil {
			return nil, err
		}
		files, err := chatlog.MessageBatchFiles(ctx, tx.Client(), id, rows...)
		if err != nil {
			return nil, err
		}
		drafts := make(map[string]string)
		if root != "" && len(rows) > 0 {
			keys := make([]string, 0, len(rows))
			for _, row := range rows {
				keys = append(keys, row.Key)
			}
			inputs, err := tx.Submission.Query().Where(submission.KeyIn(keys...)).
				Select(submission.FieldKey, submission.FieldDraft, submission.FieldSkills).All(ctx)
			if err != nil {
				return nil, err
			}
			for _, input := range inputs {
				var skills []json.RawMessage
				if err := json.Unmarshal(input.Skills, &skills); err != nil {
					return nil, err
				}
				if len(skills) != 0 {
					drafts[input.Key] = input.Draft
				}
			}
		}
		for _, row := range rows {
			body := row.Body
			if draft, exists := drafts[row.Key]; exists {
				body = draft
			} else if root != "" && row.ComposerContent != nil {
				body = row.ComposerContent.Text()
			}
			body = chatlog.WithComposerReferences(body, row.ComposerContent)
			body = WithHistoryQuote(body, row, limits.QuoteChars)
			bytes += len(body) + chatlog.MessageFilesSize(files[row.Key])
			if bytes > limits.HistoryBytes && len(history) > 0 {
				history = append(history, model.NewUserMessage(fmt.Sprintf("[Earlier history omitted. Use clara__context__list with before_seq=%d to read earlier messages.]", before)))
				break batches
			}
			header := chatlog.MessageHeader{ID: row.Key, Event: row.Role, Channel: row.ChannelID, ChannelLabel: row.ChannelLabel, CreatedAt: row.CreatedAt, Source: row.ChannelSource}
			value := VisibleHistoryMessage(header, body, files[row.Key], root)
			history = append(history, value)
			before = row.ID
		}
		if len(rows) < batch {
			break
		}
	}
	slices.Reverse(history)
	return history, nil
}

func ResetProjectContextFloor(ctx context.Context, tx *ent.Tx, chat *ent.Conversation) error {
	latest, err := tx.Run.Query().Where(run.ConversationIDEQ(chat.ID)).
		Order(run.BySequence(entsql.OrderDesc())).First(ctx)
	if err != nil && !ent.IsNotFound(err) {
		return err
	}
	floor := chat.ContextFloor
	if latest != nil {
		floor = max(floor, latest.Sequence)
	}
	if err := tx.Conversation.UpdateOneID(chat.ID).ClearSeed().SetContextFloor(floor).Exec(ctx); err != nil {
		return err
	}
	if floor > chat.ContextFloor {
		_, err := tx.AgentContextRunUsage.Delete().Where(agentcontextrunusage.ConversationIDEQ(chat.ID)).Exec(ctx)
		return err
	}
	return nil
}

func VisibleHistoryMessage(header chatlog.MessageHeader, body string, attachments []chatlog.MessageAttachment, root string) model.Message {
	if header.Event == "assistant" {
		return model.Message{Role: model.MessageRoleAssistant, Content: []model.MessagePart{model.TextPart{Text: body}}}
	}
	text := chatlog.WithAttachments(body, attachments, root)
	return model.NewUserMessage(header.ForConversation().Prepend(text))
}

func WithQuestionQuote(body, quote string) string {
	if quote == "" {
		return body
	}
	return "Answering the following question(s):\n" + quote + "\n\n" + body
}

func WithReplyQuote(body, quote string) string {
	if quote == "" {
		return body
	}
	return "Replying to the following message:\n" + quote + "\n\n" + body
}

func LimitedReplyQuote(quote, ref string, channel bool, maxRunes int) string {
	count := 0
	for index := range quote {
		if count == maxRunes {
			offset := "offset"
			if channel {
				offset = "quote_offset"
			}
			return quote[:index] + fmt.Sprintf("\n[Quote continues. Use clara__context__list with message_id=%q and %s=%d.]", ref, offset, count)
		}
		count++
	}
	return quote
}

func WithHistoryQuote(body string, row *ent.Message, maxRunes int) string {
	if len(row.QuestionReplies) > 0 {
		return row.QuestionReplies.ModelText()
	}
	if row.QuestionQuote != "" {
		return WithQuestionQuote(body, row.QuestionQuote)
	}
	if row.ChannelSource != nil {
		return WithReplyQuote(body, LimitedReplyQuote(row.ChannelSource.QuotedText, chatlog.MessageReference(row), true, maxRunes))
	}
	return body
}
