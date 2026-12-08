package agent

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"

	"clara/internal/apperror"
	"clara/internal/db/ent"
	"clara/internal/db/ent/agentcontext"
	"clara/internal/db/ent/delegation"
	"clara/internal/db/ent/event"
	"clara/internal/db/ent/message"
	"clara/internal/db/ent/run"
)

var ErrStaleContinue = apperror.New("continue_stale", "This turn can no longer be continued")

type continuedTurn struct {
	run         *ent.Run
	checkpoint  *checkpoint
	sequence    int64
	delegations []string
}

func replayableCheckpoint(current *ent.Run) *checkpoint {
	if current.State != run.StateFailed || current.BackgroundTick || len(current.Checkpoint) == 0 {
		return nil
	}
	var saved checkpoint
	if err := json.Unmarshal(current.Checkpoint, &saved); err != nil || saved.ContextVersion == 0 ||
		saved.Complete || len(saved.History) == 0 || len(saved.Staged) != 0 || len(saved.Results) != 0 || len(saved.Effects) != 0 {
		return nil
	}
	if saved.ModelReplayable != nil {
		if !*saved.ModelReplayable {
			return nil
		}
	} else {
		// Before replay eligibility was recorded, Cloud only offered locally executed tools.
		_, failure := apperror.Decode(current.Error)
		if failure.Reason != "upstream_stream_interrupted" || failure.UpstreamHTTPStatus != http.StatusBadGateway {
			return nil
		}
	}
	return &saved
}

// ContinueTarget returns the current failed turn and its failure event sequence.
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
	saved := replayableCheckpoint(current)
	if saved == nil {
		return nil, nil
	}
	compatible, err := tx.AgentContext.Query().Where(agentcontext.ConversationIDEQ(chat.ID), agentcontext.VersionEQ(saved.ContextVersion)).Exist(ctx)
	if err != nil || !compatible {
		return nil, err
	}
	read, err := hasDeliveredInput(ctx, tx, job{turn: current.ID, kind: string(current.Kind)})
	if err != nil || !read {
		return nil, err
	}
	delegations, compatible, err := continueDelegations(ctx, tx, current)
	if err != nil || !compatible {
		return nil, err
	}
	sequence, err := tx.Event.Query().Where(event.TurnIDEQ(current.ID), event.ConversationIDEQ(chat.ID),
		event.KindEQ("state"), event.BodyEQ(string(run.StateFailed))).Order(ent.Desc(event.FieldID)).FirstID(ctx)
	if err != nil {
		return nil, ent.MaskNotFound(err)
	}
	return &continuedTurn{run: current, checkpoint: saved, sequence: sequence, delegations: delegations}, nil
}

// ContinueTurn reopens a failed model step without moving consumed inputs or tool results.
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
		if err := s.canSubmit(ctx, tx, account, conversation); err != nil {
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
		update := tx.Run.Update().Where(run.IDEQ(turn), run.StateEQ(run.StateFailed)).SetState(run.StateRunning).
			SetError("").SetFinishedAt(0).SetCheckpoint(rawCheckpoint)
		if selection != nil {
			alias := selection.Alias
			if s.SelectModel != nil {
				alias, err = s.SelectModel(ctx, tx, alias, selection.Effort)
				if err != nil {
					return err
				}
			}
			update.SetModelAlias(alias).SetReasoningEffort(selection.Effort)
		}
		count, err := update.Save(ctx)
		if err != nil {
			return err
		}
		if count != 1 {
			return ErrStaleContinue
		}
		if candidate.run.PlanID != "" {
			if !chat.PlanMode {
				return ErrStaleContinue
			}
			plan, err := tx.ConversationPlan.Get(ctx, candidate.run.PlanID)
			if err != nil {
				return err
			}
			_, pending, err := ReadConversationPlans(ctx, tx.Client(), chat)
			if err != nil {
				return err
			}
			if plan.State != planPaused || plan.TurnID != turn || pending != nil {
				return ErrStaleContinue
			}
			if err := bindPlanRun(ctx, tx, chat.ID, plan.ID, turn); err != nil {
				return err
			}
			if err := planChanged(ctx, s.DB, tx, chat.ID, turn); err != nil {
				return err
			}
		}
		if len(candidate.delegations) > 0 {
			count, err := tx.Delegation.Update().Where(delegation.IDIn(candidate.delegations...), delegation.TurnIDEQ(turn), delegation.StatusEQ("failed")).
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
