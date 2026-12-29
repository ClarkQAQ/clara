package agent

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
	"clara/internal/relay"
	"clara/pkg/core"
)

const PromptSuggestionEvent = "prompt.suggestion"

// A stored turn ID alone can outlive the process that started prediction.
func (s *Service) PromptSuggestionPending(turn string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.suggestionCancels[turn] != nil
}

// The dispatcher owns the worker. Releasing a turn or closing the browser
// must not cancel its prediction, but shutting down the service must.
func (s *Service) suggestionWorker(parent context.Context, j job) func(*core.SuggestionSource, bool) {
	return func(source *core.SuggestionSource, private bool) {
		ctx, cancel := context.WithCancel(logging.WithRunID(parent, j.turn))
		if private {
			ctx = relay.WithoutRequestBodyLogging(ctx)
		}
		s.mu.Lock()
		s.suggestionCancels[j.turn] = cancel
		s.mu.Unlock()
		s.workers.Go(func() {
			defer func() {
				cancel()
				s.mu.Lock()
				delete(s.suggestionCancels, j.turn)
				s.mu.Unlock()
			}()
			if err := s.predictPrompt(ctx, j, source); err != nil && ctx.Err() == nil {
				s.Log.DebugContext(ctx, "prompt suggestion unavailable", "error_type", fmt.Sprintf("%T", err))
			}
		})
	}
}

func canSuggestPrompt(ctx context.Context, client *ent.Client, j job) (bool, error) {
	settings, err := readComposerSettings(ctx, client, j.account)
	if err != nil || !settings.PromptSuggestions {
		return false, err
	}
	chat := client.Conversation.Query().Where(
		conversation.IDEQ(j.conversation), conversation.AccountIDEQ(j.account), conversation.KindEQ(conversation.KindOrdinary),
		conversation.SuggestionTurnIDEQ(j.turn), conversation.PromptSuggestionEQ(""),
		conversation.LockedEQ(false), conversation.ArchivedEQ(false),
		conversation.Not(conversation.HasSubmissionsWith(submission.StatusIn(submission.StatusQueued, submission.StatusPendingEdit))),
		conversation.Not(conversation.HasPlansWith(conversationplan.StateEQ(planPending))),
		conversation.Not(conversation.HasQuestionWaitsWith(questionwait.ResolvedAtEQ(0))),
	)
	input := conversation.HasMessagesWith(message.RoleEQ("user"),
		message.HasTurnInputsWith(turninput.TurnIDEQ(j.turn), turninput.DeliveredEQ(true)))
	if j.planID != "" {
		// A resumed plan can continue without a new message. An approval
		// from another agent does not make a delegated run a user turn.
		input = conversation.Or(input, conversation.HasMessagesWith(message.RoleEQ("user"),
			message.KeyEQ(approvalMessageKey(j.conversation, j.planID))))
	}
	return chat.Where(input).Exist(ctx)
}

func (s *Service) predictPrompt(ctx context.Context, j job, source *core.SuggestionSource) error {
	text, usage, predictErr := source.Predict(relay.WithModelCall(ctx))
	// A canceled or superseded call may still have incurred usage.
	write := context.WithoutCancel(ctx)
	err := s.DB.Write(write, func(tx *ent.Tx) error {
		if _, err := s.DB.LockAccount(write, tx, j.account); err != nil {
			return ent.MaskNotFound(err)
		}
		if err := recordUsage(write, tx, j.account, usage); err != nil {
			return err
		}
		chat, err := lockOwnedConversation(write, s.DB, tx, j.account, j.conversation)
		if err != nil {
			return ent.MaskNotFound(err)
		}
		if chat.SuggestionTurnID != j.turn || chat.PromptSuggestion != "" {
			return nil
		}
		save := text != "" && predictErr == nil && ctx.Err() == nil
		if save {
			save, predictErr = canSuggestPrompt(write, tx.Client(), j)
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
		return insertEvent(write, s.DB, tx, chat.ID, "", PromptSuggestionEvent, "")
	})
	if err != nil {
		return err
	}
	return predictErr
}

func afterSuggestionCommit(tx *ent.Tx, apply func()) {
	tx.OnCommit(func(next ent.Committer) ent.Committer {
		return ent.CommitFunc(func(ctx context.Context, tx *ent.Tx) error {
			if err := next.Commit(ctx, tx); err != nil {
				return err
			}
			apply()
			return nil
		})
	})
}

func (s *Service) cancelSuggestionAfterCommit(tx *ent.Tx, turn string) {
	if turn == "" {
		return
	}
	afterSuggestionCommit(tx, func() {
		s.mu.Lock()
		cancel := s.suggestionCancels[turn]
		s.mu.Unlock()
		if cancel != nil {
			cancel()
		}
	})
}

func (s *Service) clearPromptSuggestion(ctx context.Context, tx *ent.Tx, chat *ent.Conversation) error {
	if chat.SuggestionTurnID == "" {
		return nil
	}
	if chat.Kind == conversation.KindOrdinary && chat.PromptSuggestion == "" {
		s.cancelSuggestionAfterCommit(tx, chat.SuggestionTurnID)
	}
	chat.SuggestionTurnID, chat.PromptSuggestion = "", ""
	return tx.Conversation.UpdateOneID(chat.ID).SetSuggestionTurnID("").SetPromptSuggestion("").Exec(ctx)
}

// ClearPromptSuggestions runs under the account lock in the preference transaction.
func (s *Service) ClearPromptSuggestions(ctx context.Context, tx *ent.Tx, account string) error {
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
			s.cancelSuggestionAfterCommit(tx, chat.SuggestionTurnID)
		}
		if err := insertEvent(ctx, s.DB, tx, chat.ID, "", PromptSuggestionEvent, ""); err != nil {
			return err
		}
	}
	return nil
}
