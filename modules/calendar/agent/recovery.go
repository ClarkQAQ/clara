package reminder

import (
	"context"
	"encoding/json"
	"errors"

	ent "clara/ent/cloud"
	"clara/internal/selected/calendar/cloud"
	"clara/internal/selected/chat/cloud/checkpoint"
	turnstate "clara/internal/selected/chat/cloud/turn"
	"clara/pkg/codemode"
	"clara/pkg/core"
	"clara/pkg/model"
	"clara/pkg/tool"
)

func (s *Service) RecoverScript(ctx context.Context, j turnstate.Job, call model.ToolCall) (any, error) {
	if s.Calendar == nil {
		return nil, codemode.ErrUncertain
	}
	result, err := s.Calendar.RecoverMutation(ctx, j.Account, operationID(j.Turn, core.ScriptRequestID(ctx, call.ID)))
	if err != nil {
		return nil, errors.Join(codemode.ErrUncertain, err)
	}
	return Mutation(result), nil
}

func (s *Service) RecoverEffects(ctx context.Context, client *ent.Client, j turnstate.Job, state *checkpoint.State) error {
	if s.Calendar == nil {
		return nil
	}
	// The calendar transaction can commit immediately before Code Mode saves its
	// receipt. Reconcile these effects before the host checks for unknown work.
	if len(state.Script) != 0 && len(state.Effects) != 0 {
		var script struct {
			ID      string
			Journal struct{ Calls []struct{ ID, Name string } }
		}
		if err := json.Unmarshal(state.Script, &script); err != nil {
			return err
		}
		for _, call := range script.Journal.Calls {
			if !Writes(call.Name) || !state.Effects[call.ID] {
				continue
			}
			key := call.ID
			if script.ID != "" {
				key = script.ID + "/" + key
			}
			_, err := s.Calendar.RecoverMutationWithClient(ctx, client, j.Account, operationID(j.Turn, key))
			if err == nil {
				delete(state.Effects, call.ID)
			} else if !errors.Is(err, calendar.ErrNotFound) {
				return err
			}
		}
	}
	for _, message := range state.Staged {
		for _, part := range message.Content {
			call, ok := model.AsMessagePart[model.ToolCallPart](part)
			if !ok || call.ProviderExecuted || !Writes(call.ToolName) ||
				!state.Effects[call.ToolCallID] || state.SavedToolResult(call.ToolCallID).Output != nil {
				continue
			}
			result, err := s.Calendar.RecoverMutationWithClient(ctx, client, j.Account, operationID(j.Turn, call.ToolCallID))
			var output model.ToolResultOutputContent
			switch {
			case errors.Is(err, calendar.ErrNotFound), errors.Is(err, calendar.ErrInvalid):
				output = checkpoint.RecoveryError("The calendar change was not committed. Read the current state before retrying.")
			case err != nil:
				return err
			default:
				receipt, err := tool.JSONResult(Mutation(result))
				if err != nil {
					return err
				}
				output = model.ToolResultOutputContentText{Text: receipt.Content}
			}
			state.SaveToolResult(model.ToolResultPart{ToolCallID: call.ToolCallID, Output: output})
		}
	}
	return nil
}
