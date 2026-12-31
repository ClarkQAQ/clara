package recovery

import (
	"context"

	ent "clara/ent/cloud"
	"clara/ent/cloud/run"
	"clara/internal/selected/chat/cloud/checkpoint"
	runevents "clara/internal/selected/chat/cloud/events"
	turnstate "clara/internal/selected/chat/cloud/turn"
	"clara/pkg/model"
)

func ProviderToolPart(part model.StreamPart) (string, bool) {
	if call, ok := model.AsContentType[model.ToolCallContent](part.Content); ok && call.ProviderExecuted {
		return call.ToolCallID, true
	}
	if result, ok := model.AsContentType[model.ToolResultContent](part.Content); ok && result.ProviderExecuted {
		return result.ToolCallID, true
	}
	return part.ID, part.ProviderExecuted
}

func ProviderToolsSaved(messages []model.Message, observed map[string]struct{}) bool {
	for _, entry := range messages {
		for _, part := range entry.Content {
			if call, ok := model.AsMessagePart[model.ToolCallPart](part); ok && call.ProviderExecuted {
				delete(observed, call.ToolCallID)
			}
		}
	}
	return len(observed) == 0
}

func (s *Service) RecordProviderToolBoundary(ctx context.Context, j turnstate.Job, state *checkpoint.State) error {
	// Provider-side work can arrive just as Stop transitions the run. Save the
	// evidence before the worker releases the run to stop finalization.
	write, cancel := context.WithTimeout(context.WithoutCancel(ctx), s.Settings.Limits().PersistTimeout)
	defer cancel()
	firstToolBoundary := state.ToolBoundary == nil || !*state.ToolBoundary
	state.ToolBoundary, state.RecoveryBlocked = new(true), true
	return s.DB.Write(write, func(tx *ent.Tx) error {
		if _, err := s.DB.LockConversation(write, tx, j.Conversation); err != nil {
			return err
		}
		current, err := tx.Run.Query().Where(run.IDEQ(j.Turn), run.StateIn(run.StateRunning, run.StateStopping)).Only(write)
		if err != nil {
			return err
		}
		if err := checkpoint.WriteCheckpointForState(write, s.DB, tx, j, state, current.State); err != nil {
			return err
		}
		if firstToolBoundary {
			return runevents.InsertEvent(write, s.DB, tx, j.Conversation, j.Turn, checkpoint.ToolBoundaryEvent, "")
		}
		return nil
	})
}
