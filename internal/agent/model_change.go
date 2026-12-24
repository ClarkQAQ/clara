package agent

import (
	"cmp"
	"context"
	"errors"

	ent "clara/ent/cloud"
	"clara/ent/cloud/event"
	"clara/internal/relay"
	store "clara/internal/store/cloud"
)

const ModelSelectionChanged = "model.selection"

type ModelChange struct {
	Previous  ModelSelection
	Current   ModelSelection
	Inherited bool `json:",omitempty"`
}

func conversationSelection(chat *ent.Conversation) ModelSelection {
	return ModelSelection{Alias: chat.ModelAlias, Effort: chat.ReasoningEffort, RuntimeMode: chat.RuntimeMode}
}

func (s *Service) recordModelChange(ctx context.Context, tx *ent.Tx, chat *ent.Conversation, next ModelSelection, submitted bool) error {
	previous := conversationSelection(chat)
	if previous == next {
		return nil
	}
	sequence, err := latestMessageSequence(ctx, tx.Client(), chat.ID)
	// A selection sent with the first prompt initializes the conversation.
	if err != nil || (submitted && sequence == 0) {
		return err
	}
	if s.SelectModel != nil && (previous.Alias == "" || next.Alias == "") {
		fallback, err := s.SelectModel(ctx, tx, chat.AccountID, "", "")
		if err != nil && !errors.Is(err, relay.ErrModel) {
			return err
		}
		previous.Alias = cmp.Or(previous.Alias, fallback)
		next.Alias = cmp.Or(next.Alias, fallback)
	}
	if previous.Alias == next.Alias && cmp.Or(previous.RuntimeMode, previous.Effort) == cmp.Or(next.RuntimeMode, next.Effort) {
		return nil
	}
	_, err = s.DB.AppendTimeline(ctx, tx, store.TimelineEvent{
		ConversationID: chat.ID, Kind: ModelSelectionChanged, AfterMessageSequence: &sequence,
		Body: promptJSON(ModelChange{Previous: previous, Current: next}), CreatedAt: now(),
	})
	return err
}

func (s *Service) saveSubmittedSelection(ctx context.Context, tx *ent.Tx, chat *ent.Conversation, next ModelSelection) error {
	if conversationSelection(chat) == next {
		return nil
	}
	if err := s.recordModelChange(ctx, tx, chat, next, true); err != nil {
		return err
	}
	return tx.Conversation.UpdateOneID(chat.ID).SetModelAlias(next.Alias).SetReasoningEffort(next.Effort).SetRuntimeMode(next.RuntimeMode).Exec(ctx)
}

func branchModelChanges(ctx context.Context, tx *ent.Tx, source string, through int64) ([]*ent.Event, error) {
	query := tx.Event.Query().Where(event.ConversationIDEQ(source), event.KindEQ(ModelSelectionChanged), event.AfterMessageSequenceNotNil())
	if through != 0 {
		query.Where(event.AfterMessageSequenceLT(through))
	}
	return query.Order(ent.Asc(event.FieldAfterMessageSequence, event.FieldID)).All(ctx)
}
