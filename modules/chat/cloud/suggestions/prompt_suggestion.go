package suggestions

import (
	"context"
	"fmt"

	ent "clara/ent/cloud"
	"clara/ent/cloud/conversation"
	"clara/ent/cloud/conversationplan"
	"clara/ent/cloud/message"
	"clara/ent/cloud/questionwait"
	"clara/ent/cloud/submission"
	"clara/ent/cloud/turninput"
	"clara/internal/logging"
	"clara/internal/selected/chat/cloud/checkpoint"
	runevents "clara/internal/selected/chat/cloud/events"
	chatlog "clara/internal/selected/chat/cloud/history"
	turnstate "clara/internal/selected/chat/cloud/turn"
	accounting "clara/internal/selected/chat/cloud/usage"
	"clara/internal/selected/models/cloud"
	"clara/pkg/core"
)

const PromptSuggestionEvent = "prompt.suggestion"

// A stored turn ID alone can outlive the process that started prediction.
func (s *Service) Pending(turn string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.suggestionCancels[turn] != nil
}

// The dispatcher owns the worker. Releasing a turn or closing the browser
// must not cancel its prediction, but shutting down the service must.
func (s *Service) Worker(parent context.Context, j turnstate.Job) func(*core.SuggestionSource, bool) {
	return func(source *core.SuggestionSource, private bool) {
		ctx, cancel := context.WithCancel(logging.WithRunID(parent, j.Turn))
		if private {
			ctx = relay.WithoutRequestBodyLogging(ctx)
		}
		s.mu.Lock()
		s.suggestionCancels[j.Turn] = cancel
		s.mu.Unlock()
		s.Background.Go(func() {
			defer func() {
				cancel()
				s.mu.Lock()
				delete(s.suggestionCancels, j.Turn)
				s.mu.Unlock()
			}()
			if err := s.predictPrompt(ctx, j, source); err != nil && ctx.Err() == nil {
				s.Log.DebugContext(ctx, "prompt suggestion unavailable", "error_type", fmt.Sprintf("%T", err))
			}
		})
	}
}

func CanSuggestPrompt(ctx context.Context, client *ent.Client, j turnstate.Job) (bool, error) {
	settings, err := runevents.ReadComposerSettings(ctx, client, j.Account)
	if err != nil || !settings.PromptSuggestions {
		return false, err
	}
	chat := client.Conversation.Query().Where(
		conversation.IDEQ(j.Conversation), conversation.AccountIDEQ(j.Account), conversation.KindEQ(conversation.KindOrdinary),
		conversation.SuggestionTurnIDEQ(j.Turn), conversation.PromptSuggestionEQ(""),
		conversation.LockedEQ(false), conversation.ArchivedEQ(false),
		conversation.Not(conversation.HasSubmissionsWith(submission.StatusIn(submission.StatusQueued, submission.StatusPendingEdit))),
		conversation.Not(conversation.HasPlansWith(conversationplan.StateEQ(checkpoint.PlanPending))),
		conversation.Not(conversation.HasQuestionWaitsWith(questionwait.ResolvedAtEQ(0))),
	)
	input := conversation.HasMessagesWith(message.RoleEQ("user"),
		message.HasTurnInputsWith(turninput.TurnIDEQ(j.Turn), turninput.DeliveredEQ(true)))
	if j.PlanID != "" {
		// A resumed plan can continue without a new message. An approval
		// from another agent does not make a delegated run a user turn.
		input = conversation.Or(input, conversation.HasMessagesWith(message.RoleEQ("user"),
			message.KeyEQ(chatlog.ApprovalMessageKey(j.Conversation, j.PlanID))))
	}
	return chat.Where(input).Exist(ctx)
}

func (s *Service) predictPrompt(ctx context.Context, j turnstate.Job, source *core.SuggestionSource) error {
	text, usage, predictErr := source.Predict(relay.WithModelCall(ctx))
	// A canceled or superseded call may still have incurred usage.
	write := context.WithoutCancel(ctx)
	err := s.DB.Write(write, func(tx *ent.Tx) error {
		if _, err := s.DB.LockAccount(write, tx, j.Account); err != nil {
			return ent.MaskNotFound(err)
		}
		if err := accounting.RecordUsage(write, tx, j.Account, usage); err != nil {
			return err
		}
		chat, err := runevents.LockOwnedConversation(write, s.DB, tx, j.Account, j.Conversation)
		if err != nil {
			return ent.MaskNotFound(err)
		}
		if chat.SuggestionTurnID != j.Turn || chat.PromptSuggestion != "" {
			return nil
		}
		save := text != "" && predictErr == nil && ctx.Err() == nil
		if save {
			save, predictErr = CanSuggestPrompt(write, tx.Client(), j)
		}
		update := tx.Conversation.UpdateOneID(chat.ID)
		if save {
			update.SetPromptSuggestion(text)
		} else {
			update.SetSuggestionTurnID("")
		}
		if err := update.Exec(write); err != nil {
			return err
		}
		return runevents.InsertEvent(write, s.DB, tx, chat.ID, "", PromptSuggestionEvent, "")
	})
	if err != nil {
		return err
	}
	return predictErr
}

func (s *Service) CancelSuggestionAfterCommit(tx *ent.Tx, turn string) {
	if turn == "" {
		return
	}
	checkpoint.AfterCommit(tx, func() {
		s.mu.Lock()
		cancel := s.suggestionCancels[turn]
		s.mu.Unlock()
		if cancel != nil {
			cancel()
		}
	})
}

func (s *Service) ClearPromptSuggestion(ctx context.Context, tx *ent.Tx, chat *ent.Conversation) error {
	if chat.SuggestionTurnID == "" {
		return nil
	}
	if chat.Kind == conversation.KindOrdinary && chat.PromptSuggestion == "" {
		s.CancelSuggestionAfterCommit(tx, chat.SuggestionTurnID)
	}
	chat.SuggestionTurnID, chat.PromptSuggestion = "", ""
	return tx.Conversation.UpdateOneID(chat.ID).SetSuggestionTurnID("").SetPromptSuggestion("").Exec(ctx)
}

// Clear runs under the account lock in the preference transaction.
func (s *Service) Clear(ctx context.Context, tx *ent.Tx, account string) error {
	filter := conversation.And(conversation.AccountIDEQ(account), conversation.SuggestionTurnIDNEQ(""))
	chats, err := tx.Conversation.Query().Where(filter).
		Select(conversation.FieldID, conversation.FieldKind, conversation.FieldSuggestionTurnID, conversation.FieldPromptSuggestion).All(ctx)
	if err != nil || len(chats) == 0 {
		return err
	}
	if err := tx.Conversation.Update().Where(filter).SetSuggestionTurnID("").SetPromptSuggestion("").Exec(ctx); err != nil {
		return err
	}
	for _, chat := range chats {
		if chat.Kind != conversation.KindOrdinary {
			continue
		}
		if chat.PromptSuggestion == "" {
			s.CancelSuggestionAfterCommit(tx, chat.SuggestionTurnID)
		}
		if err := runevents.InsertEvent(ctx, s.DB, tx, chat.ID, "", PromptSuggestionEvent, ""); err != nil {
			return err
		}
	}
	return nil
}
