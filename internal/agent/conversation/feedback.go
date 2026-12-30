package conversation

import (
	"cmp"
	"context"
	"encoding/json"
	"slices"

	ent "clara/ent/cloud"
	"clara/ent/cloud/conversation"
	"clara/ent/cloud/event"
	"clara/ent/cloud/message"
	"clara/ent/cloud/messagefeedback"
	"clara/ent/cloud/messagefeedbacksnapshotitem"
	"clara/ent/cloud/tooloutput"
	"clara/internal/agent/activity"
	runevents "clara/internal/agent/events"
	chatlog "clara/internal/agent/history"
	"clara/internal/agent/host"
	store "clara/internal/store/cloud"
	entsql "entgo.io/ent/dialect/sql"
)

const (
	FeedbackNone int64 = iota
	FeedbackPositive
	FeedbackNegative
	FeedbackExecutionError
)

type FeedbackEvent struct {
	ID       string `json:"id"`
	Feedback int64  `json:"feedback"`
}

func (s *Service) SetMessageFeedback(ctx context.Context, account, owner, key string, feedback int64) (int64, error) {
	if feedback < FeedbackNone || feedback > FeedbackNegative {
		return 0, host.ErrInvalid
	}
	body, err := json.Marshal(FeedbackEvent{ID: key, Feedback: feedback})
	if err != nil {
		return 0, err
	}
	var revision int64
	err = s.DB.Write(ctx, func(tx *ent.Tx) error {
		if _, err := s.DB.LockAccount(ctx, tx, account); err != nil {
			return err
		}
		chat, err := runevents.MutableConversation(ctx, s.DB, tx, account, owner)
		if err != nil {
			return err
		}
		if chat.Temporary {
			return ErrTemporaryConversation
		}
		replies := tx.Message.Query().Where(message.KeyEQ(key), message.ConversationIDEQ(owner),
			message.RoleEQ("assistant"), message.AttachmentIsNil())
		if chat.Kind == conversation.KindClara {
			replies.Where(message.TurnIDNEQ(""))
		}
		target, err := replies.Only(ctx)
		if err != nil {
			return err
		}
		if target.Feedback == feedback && (feedback == FeedbackNone || target.FeedbackRevision != 0) {
			revision = target.FeedbackRevision
			return nil
		}
		at := host.Now()
		change, err := s.DB.AppendTimeline(ctx, tx, store.TimelineEvent{
			ConversationID: owner, Kind: "feedback", Body: string(body), CreatedAt: at,
		})
		if err != nil {
			return err
		}
		revision = change.ID
		if err := tx.Message.UpdateOneID(target.ID).SetFeedback(feedback).SetFeedbackRevision(revision).Exec(ctx); err != nil {
			return err
		}
		if chat.Kind == conversation.KindClara {
			return nil
		}
		existing, err := tx.MessageFeedback.Update().Where(messagefeedback.MessageIDEQ(key)).
			SetFeedback(feedback).SetUpdatedAt(at).Save(ctx)
		if err != nil || existing != 0 || feedback == FeedbackNone {
			return err
		}
		if err := tx.MessageFeedback.Create().SetID(revision).SetAccountID(account).SetConversationID(owner).
			SetConversationTitle(chat.Title).SetMessageID(key).SetFeedback(feedback).SetCreatedAt(at).SetUpdatedAt(at).Exec(ctx); err != nil {
			return err
		}
		return captureFeedbackSnapshot(ctx, tx, revision, target)
	})
	if err != nil {
		return 0, err
	}
	return revision, nil
}

func RecordExecutionFeedback(ctx context.Context, tx *ent.Tx, chat *ent.Conversation, change *ent.Event, detail string) error {
	return tx.MessageFeedback.Create().SetID(change.ID).SetAccountID(chat.AccountID).SetConversationID(chat.ID).
		SetConversationTitle("").SetTurnID(change.TurnID).SetFeedback(FeedbackExecutionError).SetExecutionError(detail).
		SetCreatedAt(change.CreatedAt).SetUpdatedAt(change.CreatedAt).
		OnConflictColumns(messagefeedback.FieldTurnID).Ignore().Exec(ctx)
}

type feedbackSnapshot struct {
	sequence, anchor, createdAt int64
	order                       int
	turn                        string
	kind                        messagefeedbacksnapshotitem.Kind
	body                        any
}

type FeedbackSnapshotMessage struct {
	ID              string   `json:"id"`
	Role            string   `json:"role"`
	Text            string   `json:"text"`
	ReplyTo         string   `json:"reply_to"`
	QuestionQuote   string   `json:"question_quote"`
	AttachmentNames []string `json:"attachment_names"`
}

type feedbackSnapshotTool struct {
	Name            string `json:"name"`
	Category        string `json:"category"`
	Label           string `json:"label"`
	Status          string `json:"status"`
	Input           string `json:"input"`
	Output          string `json:"output"`
	InputTruncated  bool   `json:"input_truncated"`
	OutputTruncated bool   `json:"output_truncated"`
}

func captureFeedbackSnapshot(ctx context.Context, tx *ent.Tx, feedback int64, target *ent.Message) error {
	through, err := tx.Message.Query().Where(message.ConversationIDEQ(target.ConversationID), chatlog.MessageBatchRows(target.Key)).
		Order(message.ByID(entsql.OrderDesc())).FirstID(ctx)
	if err != nil {
		return err
	}
	rows, err := tx.Message.Query().Where(message.ConversationIDEQ(target.ConversationID),
		message.IDLTE(through), store.WithoutUndeliveredSubmission()).Order(message.ByID()).All(ctx)
	if err != nil {
		return err
	}
	items := make([]feedbackSnapshot, 0, len(rows))
	type turnAnchor struct {
		assistant, last int64
	}
	anchors := make(map[string]turnAnchor)
	for _, row := range rows {
		if row.TurnID != "" {
			anchor := anchors[row.TurnID]
			anchor.last = row.ID
			if row.Role == "assistant" && len(row.Attachment) == 0 {
				anchor.assistant = row.ID
			}
			anchors[row.TurnID] = anchor
		}
		items = append(items, feedbackSnapshot{
			sequence: row.ID, anchor: row.ID, order: 1, turn: row.TurnID, createdAt: row.CreatedAt,
			kind: messagefeedbacksnapshotitem.KindMessage, body: feedbackMessageSnapshot(row),
		})
	}
	if len(anchors) > 0 {
		events, err := tx.Event.Query().Where(event.ConversationIDEQ(target.ConversationID), event.CreatedAtLTE(target.CreatedAt),
			event.KindIn("tool", "tool.call", "tool.result")).Order(event.ByID()).All(ctx)
		if err != nil {
			return err
		}
		results := make(map[string]map[int64]activity.ToolActivity)
		for _, row := range events {
			if row.Kind != "tool.result" || anchors[row.TurnID].last == 0 {
				continue
			}
			var result activity.ToolActivity
			if json.Unmarshal([]byte(row.Body), &result) != nil || result.Call == 0 {
				continue
			}
			if result.OutputRef != "" {
				output, err := tx.ToolOutput.Query().Where(tooloutput.IDEQ(result.OutputRef), tooloutput.ConversationIDEQ(target.ConversationID)).Only(store.WithoutDebugLogging(ctx))
				if ent.IsNotFound(err) {
					result.Incomplete = true
				} else if err != nil {
					return err
				} else {
					result.Detail = string(output.Content)
				}
			}
			if results[row.TurnID] == nil {
				results[row.TurnID] = make(map[int64]activity.ToolActivity)
			}
			results[row.TurnID][result.Call] = result
		}
		for _, row := range events {
			anchor := anchors[row.TurnID]
			if anchor.last == 0 || row.Kind == "tool.result" {
				continue
			}
			position, order := anchor.last, 2
			if anchor.assistant != 0 {
				position, order = anchor.assistant, 0
			}
			items = append(items, feedbackSnapshot{
				sequence: row.ID, anchor: position, order: order, turn: row.TurnID, createdAt: row.CreatedAt,
				kind: messagefeedbacksnapshotitem.KindTool, body: feedbackToolSnapshot(row, results[row.TurnID][row.ID]),
			})
		}
	}
	slices.SortFunc(items, func(a, b feedbackSnapshot) int {
		if order := cmp.Compare(a.anchor, b.anchor); order != 0 {
			return order
		}
		if order := cmp.Compare(a.order, b.order); order != 0 {
			return order
		}
		return cmp.Compare(a.sequence, b.sequence)
	})
	const batchSize = 100
	for offset := 0; offset < len(items); offset += batchSize {
		var batch []*ent.MessageFeedbackSnapshotItemCreate
		for i, item := range items[offset:min(offset+batchSize, len(items))] {
			body, err := json.Marshal(item.body)
			if err != nil {
				return err
			}
			batch = append(batch, tx.MessageFeedbackSnapshotItem.Create().SetFeedbackID(feedback).
				SetPosition(int64(offset+i+1)).SetTurnID(item.turn).SetCreatedAt(item.createdAt).SetKind(item.kind).SetBody(body))
		}
		if err := tx.MessageFeedbackSnapshotItem.CreateBulk(batch...).Exec(ctx); err != nil {
			return err
		}
	}
	return nil
}

func feedbackMessageSnapshot(row *ent.Message) FeedbackSnapshotMessage {
	value := FeedbackSnapshotMessage{
		ID: row.Key, Role: row.Role, Text: row.Body, ReplyTo: row.ReplyTo, QuestionQuote: row.QuestionQuote,
		AttachmentNames: []string{},
	}
	var files []json.RawMessage
	if len(row.Attachment) != 0 {
		value.Text = ""
		files = []json.RawMessage{row.Attachment}
	} else if row.Role == "attachment" {
		value.Text = ""
		files = []json.RawMessage{json.RawMessage(row.Body)}
	} else {
		_ = json.Unmarshal(row.Attachments, &files)
	}
	for _, raw := range files {
		var file struct {
			Name string `json:"name"`
		}
		if json.Unmarshal(raw, &file) == nil && file.Name != "" {
			value.AttachmentNames = append(value.AttachmentNames, file.Name)
		}
	}
	return value
}

func feedbackToolSnapshot(row *ent.Event, result activity.ToolActivity) feedbackSnapshotTool {
	var call activity.ToolActivity
	if row.Kind == "tool" {
		call.Name = row.Body
	} else {
		_ = json.Unmarshal([]byte(row.Body), &call)
	}
	status := result.Status
	if status == "" {
		status = call.Status
	}
	// Keep the existing feedback preview size independent of command history.
	const previewBytes = 16 << 10
	input, inputClipped := activity.ClipActivity(call.Detail, previewBytes)
	output, outputClipped := activity.ClipActivity(result.Detail, previewBytes)
	return feedbackSnapshotTool{
		Name: call.Name, Category: call.Category, Label: call.Label, Status: status,
		Input: input, Output: output, InputTruncated: call.Clipped || inputClipped, OutputTruncated: result.Clipped || outputClipped || result.Incomplete,
	}
}
