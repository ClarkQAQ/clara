package execution

import (
	"context"
	"strings"

	ent "clara/ent/cloud"
	"clara/ent/cloud/conversationtitlejob"
	"clara/ent/cloud/event"
	"clara/ent/cloud/message"
	"clara/ent/cloud/run"
	"clara/ent/cloud/turninput"
	"clara/internal/selected/channels/agent"
	chats "clara/internal/selected/chat/cloud"
	"clara/internal/selected/chat/cloud/checkpoint"
	"clara/internal/selected/chat/cloud/compaction"
	chatlog "clara/internal/selected/chat/cloud/history"
	"clara/internal/selected/chat/cloud/host"
	"clara/internal/selected/chat/cloud/retry"
	"clara/internal/selected/chat/cloud/suggestions"
	turnstate "clara/internal/selected/chat/cloud/turn"
	"clara/internal/selected/storage/cloud"
	store "clara/internal/store/cloud"
)

func (s *Service) Complete(ctx context.Context, j turnstate.Job, state *checkpoint.State) (bool, error) {
	if state.Questions != nil || strings.TrimSpace(state.Final) == "" {
		state.Suggestion = nil
	}
	var done bool
	err := s.DB.Write(ctx, func(tx *ent.Tx) error {
		if _, err := s.DB.LockAccount(ctx, tx, j.Account); err != nil {
			return err
		}
		done = true
		if err := s.finishReply(ctx, tx, j, state, "completed", ""); err != nil || state.Suggestion == nil {
			return err
		}
		if ready, err := suggestions.CanSuggestPrompt(ctx, tx.Client(), j); err != nil || !ready {
			return tx.Conversation.UpdateOneID(j.Conversation).SetSuggestionTurnID("").Exec(ctx)
		}
		// Register before the completion notice wakes timeline subscribers.
		checkpoint.AfterCommit(tx, func() {
			j.Suggest(state.Suggestion, j.Temporary || state.PrivateImage)
			state.Suggestion = nil
		})
		return nil
	})
	if err == nil {
		s.Log.DebugContext(ctx, "agent run finished", "status", "completed")
	}
	return done, err
}

func (s *Service) Finish(ctx context.Context, j turnstate.Job, state *checkpoint.State, status, detail string) error {
	write, cancel := context.WithTimeout(ctx, s.Settings.Limits().PersistTimeout)
	defer cancel()
	err := s.DB.Write(write, func(tx *ent.Tx) error {
		if _, err := s.DB.LockAccount(write, tx, j.Account); err != nil {
			return err
		}
		return s.finishReply(write, tx, j, state, status, detail)
	})
	if err == nil {
		s.Log.DebugContext(ctx, "agent run finished", "status", status)
	}
	return err
}

func finishTurn(ctx context.Context, db *store.Store, tx *ent.Tx, j turnstate.Job, state *checkpoint.State, status, detail string) error {
	return finishTurnForState(ctx, db, tx, j, state, status, detail, run.StateRunning)
}

func finishTurnForState(ctx context.Context, db *store.Store, tx *ent.Tx, j turnstate.Job, state *checkpoint.State, status, detail string, expected run.State) error {
	if err := checkpoint.WriteCheckpointForState(ctx, db, tx, j, state, expected); err != nil {
		return err
	}
	operationStatus := status
	if status == "completed" {
		operationStatus = "interrupted"
	}
	if err := compaction.FinishRunContextOperations(ctx, db, tx, j.Conversation, j.Turn, "", operationStatus); err != nil {
		return err
	}
	current, err := tx.Run.Get(ctx, j.Turn)
	if err != nil {
		return err
	}
	resident := current.Kind == run.KindClara
	if resident {
		if err := messaging.RecoverReviews(ctx, tx, j, status); err != nil {
			return err
		}
	}
	resumable := status == "failed" && state.ModelReplayable != nil && *state.ModelReplayable
	if !resumable {
		if err := blob.DiscardChatOutputs(ctx, tx, j.Account, j.Conversation); err != nil {
			return err
		}
	}
	if state.Final != "" && !resident && !resumable {
		var proposal chats.Proposal
		var isProposal bool
		if j.InPlanMode() && status == "completed" {
			proposal, isProposal = chats.ParseProposal(state.Final)
		}
		key := chatlog.AnswerMessageKey(j.Turn)
		reply, err := tx.Message.Create().SetKey(key).SetConversationID(j.Conversation).SetTurnID(j.Turn).
			SetRole("assistant").SetBody(state.Final).SetCreatedAt(host.Now()).SetPlanProposal(isProposal).Save(ctx)
		if err != nil {
			return err
		}
		if isProposal {
			state.Suggestion = nil
			if _, err := chats.DiscardPendingPlans(ctx, tx, j.Conversation); err != nil {
				return err
			}
			if _, err := chats.PersistProposal(ctx, db, tx, reply, proposal.Markdown); err != nil {
				return err
			}
		}
		if status == "completed" && strings.TrimSpace(state.Final) != "" {
			pending, err := tx.ConversationTitleJob.Query().Where(conversationtitlejob.ConversationIDEQ(j.Conversation),
				conversationtitlejob.TurnIDIsNil()).Only(ctx)
			if err != nil && !ent.IsNotFound(err) {
				return err
			}
			if pending != nil {
				input, err := tx.Message.Query().Where(message.ConversationIDEQ(j.Conversation), message.RoleIn("user", "channel"),
					message.HasTurnInputsWith(turninput.TurnIDEQ(j.Turn), turninput.DeliveredEQ(true))).
					Order(ent.Asc(message.FieldID)).First(ctx)
				if err != nil && !ent.IsNotFound(err) {
					return err
				}
				if input != nil && len(input.QuestionReplies) > 0 {
					// A question-only first turn leaves the title job for the first final reply.
					input, err = tx.Message.Query().Where(message.ConversationIDEQ(j.Conversation), message.RoleIn("user", "channel"),
						message.HasTurnInputsWith(turninput.DeliveredEQ(true))).Order(message.ByID()).First(ctx)
					if err != nil {
						return err
					}
				}
				if input != nil {
					update := tx.ConversationTitleJob.UpdateOneID(pending.ID).SetTurnID(j.Turn).SetMessageID(input.ID)
					if state.PrivateImage {
						update.SetPrivate(true)
					}
					if err := update.Exec(ctx); err != nil {
						return err
					}
				}
			}
		}
	}

	finish := tx.Run.UpdateOneID(j.Turn).SetState(run.State(status)).SetError(detail).SetFinishedAt(host.Now())
	if current.WaitingDeviceID != "" || state.DeviceUnknown {
		finish.SetWaitingDeviceID("").SetWaitingDeviceSession("")
		db.NotifyAccountActivityAfterCommit(tx, j.Account)
	}
	if status == "completed" && resident {
		finish.ClearCheckpoint()
	}
	if err := finish.Exec(ctx); err != nil {
		return err
	}
	if err := chats.FinishPlanRun(ctx, db, tx, current, state, status); err != nil {
		return err
	}
	floor, err := tx.Event.Query().Where(event.TurnIDEQ(j.Turn), event.KindEQ("text.delta")).Order(ent.Desc(event.FieldID)).FirstID(ctx)
	if err != nil && !ent.IsNotFound(err) {
		return err
	}
	if status == "failed" && floor != 0 && !resident {
		if err := retry.SaveFailedModelPreview(ctx, db, tx, j); err != nil {
			return err
		}
	}
	chat, err := tx.Conversation.Get(ctx, j.Conversation)
	if err != nil {
		return err
	}
	update := tx.Conversation.UpdateOneID(j.Conversation).SetStreamFloor(max(chat.StreamFloor, floor))
	if status == "completed" && state.Suggestion != nil {
		// The turn ID fences late predictions across processes and preference changes.
		update.SetSuggestionTurnID(j.Turn).SetPromptSuggestion("")
	}
	if !chat.QueuePaused && status != "completed" {
		pendingEdit, err := chats.PendingTurnEditExists(ctx, tx.Client(), j.Conversation)
		if err != nil {
			return err
		}
		if !pendingEdit {
			update.SetQueuePaused(true)
		}
	}
	if err := update.Exec(ctx); err != nil {
		return err
	}
	if _, err := tx.Event.Delete().Where(event.TurnIDEQ(j.Turn), event.KindIn("text.delta", "reasoning.preview", retry.ModelRetryEvent, retry.ModelRetryEndEvent)).Exec(ctx); err != nil {
		return err
	}
	if status == "completed" && state.Questions != nil {
		if err := chats.PostQuestions(ctx, db, tx, j, state.Questions); err != nil {
			return err
		}
	} else {
		if err := chats.FinishDelegations(ctx, db, tx, j.Turn, status, state.Final, detail, state.ContinuationSequence, chats.RecoveryHistory(state.History, j.Turn)...); err != nil {
			return err
		}
		if err := chats.CancelSynchronousQuestions(ctx, db, tx, j); err != nil {
			return err
		}
	}
	if err := chats.ReleaseInputs(ctx, db, tx, j); err != nil {
		return err
	}
	change, err := db.AppendTimeline(ctx, tx, store.TimelineEvent{
		ConversationID: j.Conversation, TurnID: j.Turn, Kind: "state", Body: status, CreatedAt: host.Now(),
	})
	if err != nil {
		return err
	}
	if status == "failed" && current.Kind == run.KindOrdinary && !chat.Temporary {
		return chats.RecordExecutionFeedback(ctx, tx, chat, change, detail)
	}
	return nil
}
