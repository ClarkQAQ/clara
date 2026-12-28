package agent

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"

	ent "clara/ent/cloud"
	"clara/ent/cloud/agentcontext"
	"clara/ent/cloud/delegation"
	"clara/ent/cloud/event"
	"clara/ent/cloud/message"
	"clara/ent/cloud/run"
	"clara/internal/apperror"
	"clara/pkg/model"
)

var ErrStaleContinue = apperror.New("continue_stale", "This turn can no longer be continued")

type continuedTurn struct {
	run         *ent.Run
	checkpoint  *checkpoint
	sequence    int64
	delegations []string
}

func replayableFailure(current *ent.Run, saved *checkpoint) bool {
	if current.State != run.StateFailed || saved.Complete {
		return false
	}
	if saved.ModelReplayable != nil {
		return *saved.ModelReplayable
	}
	// Before replay eligibility was recorded, Cloud only offered locally executed tools.
	_, failure := apperror.Decode(current.Error)
	return failure.Reason == "upstream_stream_interrupted" && failure.UpstreamHTTPStatus == http.StatusBadGateway
}

func settledCheckpoint(current *ent.Run) *checkpoint {
	if current.BackgroundTick || len(current.Checkpoint) == 0 {
		return nil
	}
	var saved checkpoint
	if err := json.Unmarshal(current.Checkpoint, &saved); err != nil || saved.ContextVersion == 0 ||
		len(saved.History) == 0 || len(saved.Staged) != 0 || len(saved.Results) != 0 || len(saved.Effects) != 0 {
		return nil
	}
	return &saved
}

func recoveryHistory(history []model.Message, turn string) []model.Message {
	for index, entry := range history {
		if entry.Metadata != nil && entry.Metadata.TurnID == turn {
			return history[index:]
		}
	}
	return nil
}

func toolExchange(messages []model.Message) bool {
	for _, entry := range messages {
		for _, part := range entry.Content {
			if _, ok := model.AsMessagePart[model.ToolCallPart](part); ok {
				return true
			}
			if _, ok := model.AsMessagePart[model.ToolResultPart](part); ok {
				return true
			}
		}
	}
	return false
}

func hasRecoveryBoundary(ctx context.Context, client *ent.Client, current *ent.Run) (bool, error) {
	var saved checkpoint
	if len(current.Checkpoint) != 0 {
		if err := json.Unmarshal(current.Checkpoint, &saved); err != nil {
			// An unreadable checkpoint cannot prove that regenerating is safe.
			return true, nil
		}
	}
	return hasRecordedRecoveryBoundary(ctx, client, current, &saved)
}

func hasRecordedRecoveryBoundary(ctx context.Context, client *ent.Client, current *ent.Run, saved *checkpoint) (bool, error) {
	if current.PlanID != "" || (saved.ToolBoundary != nil && *saved.ToolBoundary) || toolExchange(saved.Staged) ||
		len(saved.Effects) != 0 || len(saved.Results) != 0 || toolExchange(recoveryHistory(saved.History, current.ID)) {
		return true, nil
	}
	recorded, err := client.Event.Query().Where(event.ConversationIDEQ(current.ConversationID), event.TurnIDEQ(current.ID),
		event.KindIn(ToolBoundaryEvent, "tool.call", "tool.result", "tool", "question", "question.async", "task")).Exist(ctx)
	if err != nil || recorded {
		return recorded, err
	}
	recorded, err = client.Message.Query().Where(message.ConversationIDEQ(current.ConversationID), message.TurnIDEQ(current.ID),
		message.Or(message.RoleEQ("attachment"),
			message.And(message.RoleEQ("assistant"), message.Or(message.AttachmentNotNil(), message.KeyNEQ(answerMessageKey(current.ID)))))).Exist(ctx)
	if err != nil || recorded {
		return recorded, err
	}
	// A read delegation may already have sent a terminal callback.
	return client.Delegation.Query().Where(delegation.TurnIDEQ(current.ID), delegation.StatusNotIn("pending", "canceled")).Exist(ctx)
}

func acknowledgeToolOutcomes(saved *checkpoint, turn string) bool {
	found := false
	for _, entry := range recoveryHistory(saved.History, turn) {
		for i, part := range entry.Content {
			result, ok := model.AsMessagePart[model.ToolResultPart](part)
			if !ok {
				continue
			}
			output, ok := result.Output.(model.ToolResultOutputContentError)
			if ok && output.Error != nil && output.Error.Error() == toolOutcomeUnknown {
				result.Output = model.ToolResultOutputContentError{
					Error: errors.New("The user reviewed the interruption. This tool may already have run and its result is unknown. Continue without repeating this tool call."),
				}
				entry.Content[i] = result
				found = true
			}
		}
	}
	return found
}

// ContinueTarget returns the current resumable turn and its terminal event sequence.
func ContinueTarget(ctx context.Context, tx *ent.Tx, chat *ent.Conversation) (string, int64, error) {
	if chat.Archived || chat.Locked || chat.Paused {
		return "", 0, nil
	}
	if err := ensureIdle(ctx, tx, chat.ID); err != nil {
		if errors.Is(err, ErrBusy) {
			return "", 0, nil
		}
		return "", 0, err
	}
	blocked, err := hasUnconfirmedRun(ctx, tx.Client(), chat.ID)
	if err != nil || blocked {
		return "", 0, err
	}
	candidate, err := continueCandidate(ctx, tx, chat)
	if candidate == nil || err != nil {
		return "", 0, err
	}
	return candidate.run.ID, candidate.sequence, nil
}

func continueCandidate(ctx context.Context, tx *ent.Tx, chat *ent.Conversation) (*continuedTurn, error) {
	current, err := tx.Run.Query().Where(run.ConversationIDEQ(chat.ID), run.KindEQ(run.Kind(chat.Kind)), run.BackgroundTickEQ(false)).
		Order(ent.Desc(run.FieldSequence)).First(ctx)
	if err != nil {
		return nil, ent.MaskNotFound(err)
	}
	ordinary := current.Kind == run.KindOrdinary
	switch current.State {
	case run.StateFailed:
	case run.StateStopped:
		if !ordinary {
			return nil, nil
		}
	case run.StateInterrupted:
		if !ordinary || !current.Acknowledged {
			return nil, nil
		}
	default:
		return nil, nil
	}
	saved := settledCheckpoint(current)
	if saved == nil {
		return nil, nil
	}
	if ordinary {
		if saved.RecoveryBlocked || saved.Rewrite != nil {
			return nil, nil
		}
		if current.State == run.StateFailed && saved.ToolBoundary == nil && !replayableFailure(current, saved) {
			return nil, nil
		}
		boundary, err := hasRecordedRecoveryBoundary(ctx, tx.Client(), current, saved)
		if err != nil || !boundary {
			return nil, err
		}
		if current.State == run.StateInterrupted && !acknowledgeToolOutcomes(saved, current.ID) {
			return nil, nil
		}
		target, err := retryRunTarget(ctx, tx.Client(), current)
		if err != nil {
			return nil, err
		}
		later, err := laterRecoveryMessages(ctx, tx.Client(), current, target.input)
		if err != nil || later {
			return nil, err
		}
	} else if !replayableFailure(current, saved) {
		return nil, nil
	}
	compatible, err := tx.AgentContext.Query().Where(agentcontext.ConversationIDEQ(chat.ID), agentcontext.VersionEQ(saved.ContextVersion)).Exist(ctx)
	if err != nil || !compatible {
		return nil, err
	}
	read, err := hasDeliveredInput(ctx, tx, job{turn: current.ID, kind: string(current.Kind)})
	if err != nil || (!read && (!ordinary || current.PlanID == "")) {
		return nil, err
	}
	if current.PlanID != "" {
		plan, err := tx.ConversationPlan.Get(ctx, current.PlanID)
		if err != nil {
			return nil, ent.MaskNotFound(err)
		}
		if plan.State != planPaused || plan.TurnID != current.ID {
			return nil, nil
		}
		_, pending, err := ReadConversationPlans(ctx, tx.Client(), chat)
		if err != nil || pending != nil {
			return nil, err
		}
	}
	delegations, compatible, err := continueDelegations(ctx, tx, current)
	if err != nil || !compatible {
		return nil, err
	}
	sequence, err := tx.Event.Query().Where(event.TurnIDEQ(current.ID), event.ConversationIDEQ(chat.ID),
		event.KindEQ("state"), event.BodyEQ(string(current.State))).Order(ent.Desc(event.FieldID)).FirstID(ctx)
	if err != nil {
		return nil, ent.MaskNotFound(err)
	}
	return &continuedTurn{run: current, checkpoint: saved, sequence: sequence, delegations: delegations}, nil
}

// ContinueTurn reopens the current checkpoint without moving consumed inputs or tool results.
func (s *Service) ContinueTurn(ctx context.Context, account, conversation, turn string, failureSequence int64, selection *ModelSelection) error {
	if turn == "" || failureSequence <= 0 {
		return ErrInvalid
	}
	err := s.DB.Write(ctx, func(tx *ent.Tx) error {
		if _, err := s.DB.LockAccount(ctx, tx, account); err != nil {
			return err
		}
		chat, err := mutableConversation(ctx, s.DB, tx, account, conversation)
		if err != nil {
			return err
		}
		if chat.Archived {
			return ErrArchived
		}
		if chat.Paused {
			return ErrBusy
		}
		if err := ensureIdle(ctx, tx, conversation); err != nil {
			return err
		}
		if err := s.canSubmit(ctx, tx, chat); err != nil {
			return err
		}
		candidate, err := continueCandidate(ctx, tx, chat)
		if err != nil {
			return err
		}
		if candidate == nil || candidate.run.ID != turn || candidate.sequence != failureSequence {
			return ErrStaleContinue
		}
		if limit := s.Limits().QuotaConcurrentTurns; limit > 0 {
			count, err := activeRunCount(ctx, tx.Client(), account)
			if err != nil {
				return err
			}
			if count >= limit {
				return ErrBusy
			}
		}
		if chat.GroupID != "" {
			if _, err := readProject(ctx, tx.Client(), account, chat.GroupID); err != nil {
				return err
			}
		}
		candidate.checkpoint.ContinuationSequence = candidate.sequence
		rawCheckpoint, err := json.Marshal(candidate.checkpoint)
		if err != nil {
			return err
		}
		update := tx.Run.Update().Where(run.IDEQ(turn), run.StateEQ(candidate.run.State)).SetState(run.StateRunning).
			SetError("").SetFinishedAt(0).SetWakeAt(0).SetAcknowledged(false).SetCheckpoint(rawCheckpoint)
		if selection != nil {
			if !validRuntime(selection.RuntimeMode, chat.Kind == "clara") {
				return ErrInvalid
			}
			alias := selection.Alias
			if s.SelectModel != nil {
				alias, err = s.SelectModel(ctx, tx, account, alias, selection.Effort)
				if err != nil {
					return err
				}
			}
			update.SetModelAlias(alias).SetReasoningEffort(selection.Effort).SetRuntimeMode(selection.RuntimeMode)
		}
		count, err := update.Save(ctx)
		if err != nil {
			return err
		}
		if count != 1 {
			return ErrStaleContinue
		}
		if candidate.run.PlanID != "" {
			if err := bindPlanRun(ctx, tx, chat, candidate.run.PlanID, turn); err != nil {
				return err
			}
			if err := planChanged(ctx, s.DB, tx, chat.ID, turn); err != nil {
				return err
			}
		}
		if len(candidate.delegations) > 0 {
			if err := expireReports(ctx, tx, candidate.delegations); err != nil {
				return err
			}
			count, err := tx.Delegation.Update().Where(delegation.IDIn(candidate.delegations...), delegation.TurnIDEQ(turn), delegation.StatusEQ(string(candidate.run.State))).
				SetStatus("pending").SetResult("").SetFinishedAt(0).Save(ctx)
			if err != nil {
				return err
			}
			if count != len(candidate.delegations) {
				return ErrStaleContinue
			}
		}
		if err := s.preserveContinuedAnswer(ctx, tx, conversation, turn); err != nil {
			return err
		}
		if !chat.Temporary {
			s.DB.NotifyAccountActivityAfterCommit(tx, account)
		}
		return insertEvent(ctx, s.DB, tx, conversation, turn, "state", string(run.StateRunning))
	})
	if err == nil {
		s.signal()
	}
	return err
}

func (s *Service) preserveContinuedAnswer(ctx context.Context, tx *ent.Tx, conversation, turn string) error {
	answer, err := tx.Message.Query().Where(message.KeyEQ(answerMessageKey(turn)), message.ConversationIDEQ(conversation),
		message.TurnIDEQ(turn), message.RoleEQ("assistant"), message.SendKeyEQ(""), message.AttachmentIsNil()).Only(ctx)
	if err != nil {
		return ent.MaskNotFound(err)
	}
	if answer.Body != "" {
		shown, err := tx.Event.Query().Where(event.ConversationIDEQ(conversation), event.TurnIDEQ(turn),
			event.KindIn("progress", "step.text"), event.BodyEQ(answer.Body)).Exist(ctx)
		if err != nil {
			return err
		}
		if !shown {
			if err := insertEvent(ctx, s.DB, tx, conversation, turn, "progress", answer.Body); err != nil {
				return err
			}
		}
	}
	return tx.Message.DeleteOneID(answer.ID).Exec(ctx)
}
