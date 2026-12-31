package conversation

import (
	"context"
	"slices"

	ent "clara/ent/cloud"
	"clara/ent/cloud/claramessagereactioncall"
	"clara/ent/cloud/contextoperation"
	"clara/ent/cloud/event"
	"clara/ent/cloud/message"
	"clara/ent/cloud/queueoperation"
	"clara/ent/cloud/residentagent"
	"clara/ent/cloud/residentevent"
	"clara/ent/cloud/run"
	"clara/ent/cloud/submission"
	runevents "clara/internal/selected/chat/cloud/events"
	"clara/internal/selected/chat/cloud/host"
	store "clara/internal/store/cloud"
)

// TimelineClearedEvent invalidates snapshots of a personal Agent timeline.
const TimelineClearedEvent = "timeline.cleared"

const clearedClaraInputEvent = "cleared_input"

func clearedClaraInput(ctx context.Context, tx *ent.Tx, conversation, inputKey string) (string, error) {
	key, err := tx.ResidentEvent.Query().Where(residentevent.KeyEQ(inputKey), residentevent.KindEQ(clearedClaraInputEvent),
		residentevent.HasAgentWith(residentagent.ConversationIDEQ(conversation))).Select(residentevent.FieldKey).String(ctx)
	return key, ent.MaskNotFound(err)
}

// The caller holds the conversation lock and has verified that the Agent is idle.
func (s *Service) clearClaraMessages(ctx context.Context, tx *ent.Tx, chat *ent.Conversation) error {
	conversation := chat.ID
	if s.Blobs != nil {
		if err := s.Blobs.ReleaseChatFiles(ctx, tx, chat.AccountID, chat.ID, false); err != nil {
			return err
		}
	}
	if err := clearDelegationReviews(ctx, tx, conversation); err != nil {
		return err
	}
	if err := preserveClearedClaraInputKeys(ctx, tx, conversation); err != nil {
		return err
	}
	if err := store.DeleteConversationDeliveries(ctx, tx, conversation); err != nil {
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
	if err := tx.Conversation.UpdateOneID(conversation).AddQueueVersion(1).SetSuggestionTurnID("").SetPromptSuggestion("").Exec(ctx); err != nil {
		return err
	}
	return runevents.InsertEvent(ctx, s.DB, tx, conversation, "", TimelineClearedEvent, "")
}

func clearClaraSubmissions(ctx context.Context, tx *ent.Tx, chat *ent.Conversation) error {
	withWithdrawnFiles := submission.StatusEQ(submission.StatusRemoved)
	if err := tx.Submission.Update().Where(submission.ConversationIDEQ(chat.ID), withWithdrawnFiles).
		SetBody("").SetDraft("").SetReplyTo("").SetQuestionQuote("").ClearQuestionReplies().SetQuestionTurnID("").SetTurnID("").SetFingerprint("").
		SetAttachments([]byte("[]")).SetSkills([]byte("[]")).ClearComposerContent().ClearKnowledgeReferences().ClearKnowledgeContext().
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
	at := host.Now()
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
