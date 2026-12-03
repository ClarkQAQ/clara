package entstore

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"

	"clara/internal/db/ent"
	"clara/internal/db/ent/channelinput"
	"clara/internal/db/ent/claramessagereaction"
	"clara/internal/db/ent/contextoperation"
	"clara/internal/db/ent/conversation"
	"clara/internal/db/ent/conversationtitlejob"
	"clara/internal/db/ent/message"
	"clara/internal/db/ent/run"
	"clara/internal/db/ent/turninput"
	"clara/internal/id"
)

type AttachmentMigrationReport struct {
	Messages       int
	LegacyMessages int
	Attachments    int
	AddedMessages  int
}

func MessageAttachmentKey(anchor string, index int) string {
	return id.Derive("msg", "attachment", fmt.Sprintf("%s\x00%d", anchor, index))
}

func (s *Store) InspectAttachmentMigration(ctx context.Context) (report AttachmentMigrationReport, err error) {
	err = s.Read(ctx, func(tx *ent.Tx) error {
		rows, err := tx.Message.Query().Select(message.FieldID, message.FieldKey, message.FieldRole, message.FieldBody, message.FieldAttachments).All(ctx)
		if err != nil {
			return err
		}
		report, _, err = attachmentMigrationRows(rows)
		return err
	})
	return report, err
}

// MigrateMessageAttachments is run by the offline development migration command.
func (s *Store) MigrateMessageAttachments(ctx context.Context) (report AttachmentMigrationReport, err error) {
	err = s.Write(ctx, func(tx *ent.Tx) error {
		rows, err := tx.Message.Query().Order(ent.Asc(message.FieldID)).All(ctx)
		if err != nil {
			return err
		}
		var legacy map[int64][]json.RawMessage
		report, legacy, err = attachmentMigrationRows(rows)
		if err != nil || len(legacy) == 0 {
			return err
		}

		const temporaryPrefix = "migrate-attachment-message:"
		for _, row := range rows {
			if strings.HasPrefix(row.Key, temporaryPrefix) {
				return fmt.Errorf("migration key collision for %q", row.Key)
			}
		}
		sequences := make(map[string][]messageSequenceMigration)
		anchors := make(map[int64]int64, len(rows))
		maxOld := rows[len(rows)-1].ID
		for _, row := range rows {
			if err := tx.Message.UpdateOneID(row.ID).SetKey(fmt.Sprintf("%s%d", temporaryPrefix, row.ID)).Exec(ctx); err != nil {
				return err
			}
			first, last, err := cloneAttachmentMessage(ctx, tx, row, legacy[row.ID])
			if err != nil {
				return fmt.Errorf("rewrite message %q: %w", row.Key, err)
			}
			if first <= maxOld {
				return fmt.Errorf("message sequence %d is not above the old range", first)
			}
			anchors[row.ID] = first
			sequences[row.ConversationID] = append(sequences[row.ConversationID], messageSequenceMigration{row.ID, last})
		}
		if err := remapAttachmentMessageReferences(ctx, tx, anchors, sequences); err != nil {
			return err
		}
		deleted, err := tx.Message.Delete().Where(message.IDLTE(maxOld)).Exec(ctx)
		if err != nil {
			return err
		}
		count, err := tx.Message.Query().Count(ctx)
		if err != nil {
			return err
		}
		if deleted != len(rows) || count != len(rows)+report.AddedMessages {
			return fmt.Errorf("unexpected message counts after migration: removed %d, retained %d", deleted, count)
		}
		return nil
	})
	return report, err
}

func attachmentMigrationRows(rows []*ent.Message) (AttachmentMigrationReport, map[int64][]json.RawMessage, error) {
	report := AttachmentMigrationReport{Messages: len(rows)}
	legacy := make(map[int64][]json.RawMessage)
	for _, row := range rows {
		var files []json.RawMessage
		if row.Role == "attachment" {
			files = []json.RawMessage{json.RawMessage(row.Body)}
		} else if len(row.Attachments) != 0 {
			if err := json.Unmarshal(row.Attachments, &files); err != nil {
				return report, nil, fmt.Errorf("decode attachments for message %q: %w", row.Key, err)
			}
		}
		if len(files) == 0 {
			continue
		}
		for _, raw := range files {
			var file struct{ Path, Name string }
			if err := json.Unmarshal(raw, &file); err != nil || file.Path == "" || file.Name == "" {
				return report, nil, fmt.Errorf("invalid attachment in message %q", row.Key)
			}
		}
		legacy[row.ID] = files
		report.LegacyMessages++
		report.Attachments += len(files)
		report.AddedMessages += len(files)
		if row.Role == "attachment" || strings.TrimSpace(row.Body) == "" {
			report.AddedMessages--
		}
	}
	return report, legacy, nil
}

func cloneAttachmentMessage(ctx context.Context, tx *ent.Tx, row *ent.Message, files []json.RawMessage) (int64, int64, error) {
	role, body, attachment := row.Role, row.Body, row.Attachment
	start := 0
	if role == "attachment" {
		role = "assistant"
	}
	if len(files) > 0 && (row.Role == "attachment" || strings.TrimSpace(body) == "") {
		body, attachment, start = "", files[0], 1
	}
	writer := func(key, sendKey string, file json.RawMessage) *ent.MessageCreate {
		create := tx.Message.Create().SetKey(key).SetConversationID(row.ConversationID).
			SetTurnID(row.TurnID).SetRole(role).SetCreatedAt(row.CreatedAt).
			SetChannelID(row.ChannelID).SetChannelLabel(row.ChannelLabel).SetDeliveryState(row.DeliveryState).
			SetSourceAgentID(row.SourceAgentID).SetSourceName(row.SourceName).SetSendKey(sendKey)
		if row.ChannelSource != nil {
			create.SetChannelSource(row.ChannelSource)
		}
		if len(file) > 0 {
			create.SetAttachment(file)
		}
		return create
	}
	reference := row.ReferenceSequence
	if reference == 0 {
		reference = row.ID
	}
	root, err := writer(row.Key, row.SendKey, attachment).SetReferenceSequence(reference).SetBody(body).SetReplyTo(row.ReplyTo).
		SetKnowledgeReferences(row.KnowledgeReferences).SetKnowledgeContext(row.KnowledgeContext).
		SetCallback(row.Callback).SetQuestionQuote(row.QuestionQuote).SetDisliked(row.Disliked).
		SetPlanProposal(row.PlanProposal).SetFeedback(row.Feedback).SetFeedbackRevision(row.FeedbackRevision).Save(ctx)
	if err != nil {
		return 0, 0, err
	}
	last := root.ID
	for index := start; index < len(files); index++ {
		key := MessageAttachmentKey(row.Key, index)
		child, err := writer(key, row.Key, files[index]).SetBody("").Save(ctx)
		if err != nil {
			return 0, 0, err
		}
		last = child.ID
	}
	return root.ID, last, nil
}

type messageSequenceMigration struct {
	old  int64
	last int64
}

func remapMessageBoundary(sequences []messageSequenceMigration, old int64) int64 {
	index := sort.Search(len(sequences), func(i int) bool { return sequences[i].old > old })
	if index == 0 {
		return 0
	}
	return sequences[index-1].last
}

func remapAttachmentMessageReferences(ctx context.Context, tx *ent.Tx, anchors map[int64]int64, boundaries map[string][]messageSequenceMigration) error {
	for old, next := range anchors {
		for _, update := range []interface{ Exec(context.Context) error }{
			tx.ChannelInput.Update().Where(channelinput.MessageIDEQ(old)).SetMessageID(next),
			tx.ClaraMessageReaction.Update().Where(claramessagereaction.MessageIDEQ(old)).SetMessageID(next),
			tx.ConversationTitleJob.Update().Where(conversationtitlejob.MessageIDEQ(old)).SetMessageID(next),
			tx.TurnInput.Update().Where(turninput.MessageIDEQ(old)).SetMessageID(next),
		} {
			if err := update.Exec(ctx); err != nil {
				return err
			}
		}
	}
	conversations, err := tx.Conversation.Query().Where(conversation.Or(conversation.ReadSequenceGT(0), conversation.BranchAfterMessageSequenceGT(0))).
		Select(conversation.FieldReadSequence, conversation.FieldBranchAfterMessageSequence).All(ctx)
	if err != nil {
		return err
	}
	for _, chat := range conversations {
		sequence := boundaries[chat.ID]
		if err := tx.Conversation.UpdateOneID(chat.ID).SetReadSequence(remapMessageBoundary(sequence, chat.ReadSequence)).
			SetBranchAfterMessageSequence(remapMessageBoundary(sequence, chat.BranchAfterMessageSequence)).Exec(ctx); err != nil {
			return err
		}
	}
	operations, err := tx.ContextOperation.Query().Where(contextoperation.AfterMessageSequenceGT(0)).
		Select(contextoperation.FieldConversationID, contextoperation.FieldAfterMessageSequence).All(ctx)
	if err != nil {
		return err
	}
	for _, item := range operations {
		next := remapMessageBoundary(boundaries[item.ConversationID], item.AfterMessageSequence)
		if err := tx.ContextOperation.UpdateOneID(item.ID).SetAfterMessageSequence(next).Exec(ctx); err != nil {
			return err
		}
	}
	checkpoints, err := tx.Run.Query().Where(run.KindEQ(run.KindClara), run.CheckpointNotNil()).Select(run.FieldCheckpoint).All(ctx)
	if err != nil {
		return err
	}
	for _, checkpoint := range checkpoints {
		raw, err := remapAttachmentCheckpoint(checkpoint.Checkpoint, anchors)
		if err != nil {
			return fmt.Errorf("read checkpoint %q: %w", checkpoint.ID, err)
		}
		if raw != nil {
			if err := tx.Run.UpdateOneID(checkpoint.ID).SetCheckpoint(raw).Exec(ctx); err != nil {
				return err
			}
		}
	}
	return nil
}

func remapAttachmentCheckpoint(raw []byte, anchors map[int64]int64) ([]byte, error) {
	if len(raw) == 0 {
		return nil, nil
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil {
		return nil, err
	}
	data, ok := fields["ReplyReminderFor"]
	if !ok {
		return nil, nil
	}
	var old int64
	if err := json.Unmarshal(data, &old); err != nil {
		return nil, err
	}
	if old == 0 {
		return nil, nil
	}
	if next := anchors[old]; next != 0 {
		fields["ReplyReminderFor"] = fmt.Appendf(nil, "%d", next)
	} else {
		delete(fields, "ReplyReminderFor")
	}
	return json.Marshal(fields)
}
