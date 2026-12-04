package agent

import (
	"context"
	"slices"

	"clara/internal/blob"
	"clara/internal/db/ent"
	"clara/internal/db/ent/claramessagereactioncall"
	"clara/internal/db/ent/contextoperation"
	"clara/internal/db/ent/event"
	"clara/internal/db/ent/file"
	"clara/internal/db/ent/message"
	"clara/internal/db/ent/queueoperation"
	"clara/internal/db/ent/residentagent"
	"clara/internal/db/ent/residentevent"
	"clara/internal/db/ent/run"
	"clara/internal/db/ent/submission"
	"clara/internal/db/entstore"
	"entgo.io/ent/dialect/sql"
)

// TimelineClearedEvent invalidates snapshots of a personal Agent timeline.
const TimelineClearedEvent = "timeline.cleared"

const clearedClaraInputEvent = "cleared_input"

func clearedClaraInput(ctx context.Context, tx *ent.Tx, conversation string, keys ...string) (string, error) {
	key, err := tx.ResidentEvent.Query().Where(residentevent.KeyIn(keys...), residentevent.KindEQ(clearedClaraInputEvent),
		residentevent.HasAgentWith(residentagent.ConversationIDEQ(conversation))).Select(residentevent.FieldKey).String(ctx)
	return key, ent.MaskNotFound(err)
}

// The caller holds the conversation lock and has verified that the Agent is idle.
func (s *Service) clearClaraMessages(ctx context.Context, tx *ent.Tx, chat *ent.Conversation) error {
	conversation := chat.ID
	if err := preserveClearedClaraInputKeys(ctx, tx, conversation); err != nil {
		return err
	}
	if err := entstore.DeleteConversationDeliveries(ctx, tx, conversation); err != nil {
		return err
	}
	if _, err := tx.Message.Delete().Where(message.ConversationIDEQ(conversation)).Exec(ctx); err != nil {
		return err
	}
	if err := clearClaraSubmissions(ctx, tx, chat); err != nil {
		return err
	}
	if _, err := tx.QueueOperation.Delete().Where(queueoperation.ConversationIDEQ(conversation)).Exec(ctx); err != nil {
		return err
	}
	if _, err := tx.ContextOperation.Delete().Where(contextoperation.ConversationIDEQ(conversation)).Exec(ctx); err != nil {
		return err
	}
	if _, err := tx.Event.Delete().Where(event.ConversationIDEQ(conversation)).Exec(ctx); err != nil {
		return err
	}
	if _, err := tx.ClaraMessageReactionCall.Delete().Where(claramessagereactioncall.HasRunWith(run.ConversationIDEQ(conversation))).Exec(ctx); err != nil {
		return err
	}
	if err := tx.Run.Update().Where(run.ConversationIDEQ(conversation), run.CheckpointNotNil()).ClearCheckpoint().Exec(ctx); err != nil {
		return err
	}
	if err := tx.Conversation.UpdateOneID(conversation).AddQueueVersion(1).Exec(ctx); err != nil {
		return err
	}
	return insertEvent(ctx, s.DB, tx, conversation, "", TimelineClearedEvent, "")
}

func clearClaraSubmissions(ctx context.Context, tx *ent.Tx, chat *ent.Conversation) error {
	// Detach published files from the submissions being removed.
	if err := tx.File.Update().Where(file.AccountIDEQ(chat.AccountID), file.KindEQ(string(blob.ConversationFiles)),
		file.OriginConversationIDEQ(chat.ID), func(selector *sql.Selector) {
			table := sql.Table(submission.Table)
			keys := selector.New().Select(table.C(submission.FieldKey)).From(table)
			submission.ConversationIDEQ(chat.ID)(keys)
			submission.StatusEQ(submission.StatusDelivered)(keys)
			selector.Where(sql.In(selector.C(file.FieldAttachmentSubmissionKey), keys))
		}).SetAttachmentSubmissionKey("").Exec(ctx); err != nil {
		return err
	}
	// Keep the removed status for files a withdrawn draft can attach again.
	withWithdrawnFiles := submission.And(submission.StatusEQ(submission.StatusRemoved), func(selector *sql.Selector) {
		table := sql.Table(file.Table)
		files := selector.New().Select(table.C(file.FieldID)).From(table)
		file.AccountIDEQ(chat.AccountID)(files)
		file.KindEQ(string(blob.ConversationFiles))(files)
		file.OriginConversationIDEQ(chat.ID)(files)
		files.Where(sql.ColumnsEQ(table.C(file.FieldAttachmentSubmissionKey), selector.C(submission.FieldKey)))
		selector.Where(sql.Exists(files))
	})
	if err := tx.Submission.Update().Where(submission.ConversationIDEQ(chat.ID), withWithdrawnFiles).
		SetBody("").SetDraft("").SetReplyTo("").SetQuestionQuote("").SetTurnID("").SetFingerprint("").
		SetAttachments([]byte("[]")).SetSkills([]byte("[]")).ClearKnowledgeReferences().ClearKnowledgeContext().SetKnowledgeEdit(false).
		SetSourceAgentID("").SetSourceName("").SetModelAlias("").SetReasoningEffort("").SetPlanMode(false).Exec(ctx); err != nil {
		return err
	}
	_, err := tx.Submission.Delete().Where(submission.ConversationIDEQ(chat.ID), submission.Not(withWithdrawnFiles)).Exec(ctx)
	return err
}

// Retain only input keys so a retry cannot restore a cleared message.
func preserveClearedClaraInputKeys(ctx context.Context, tx *ent.Tx, conversation string) error {
	agentID, err := residentIdentity(ctx, tx.Client(), conversation)
	if err != nil {
		return err
	}
	if err := tx.ResidentEvent.Update().Where(residentevent.AgentIDEQ(agentID), residentevent.MessageIDNEQ("")).
		SetKind(clearedClaraInputEvent).SetRunID("").SetMessageID("").SetBody("").SetDelivered(true).Exec(ctx); err != nil {
		return err
	}
	keys, err := tx.Message.Query().Where(message.ConversationIDEQ(conversation), message.RoleIn("user", "channel"), message.SendKeyEQ("")).
		Select(message.FieldKey).Strings(ctx)
	if err != nil {
		return err
	}
	submitted, err := tx.Submission.Query().Where(submission.ConversationIDEQ(conversation)).Select(submission.FieldKey).Strings(ctx)
	if err != nil {
		return err
	}
	// Older direct inputs and withdrawn channel submissions can predate an inbox entry.
	at := now()
	for batch := range slices.Chunk(append(keys, submitted...), 100) {
		inputs := make([]*ent.ResidentEventCreate, 0, len(batch))
		for _, key := range batch {
			inputs = append(inputs, tx.ResidentEvent.Create().SetAgentID(agentID).SetKey(key).SetRunID("").
				SetKind(clearedClaraInputEvent).SetDelivered(true).SetCreatedAt(at))
		}
		if err := tx.ResidentEvent.CreateBulk(inputs...).OnConflictColumns(residentevent.FieldKey).DoNothing().Exec(ctx); err != nil {
			return err
		}
	}
	return nil
}
