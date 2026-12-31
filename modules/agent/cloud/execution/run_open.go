package execution

import (
	"context"

	ent "clara/ent/cloud"
	"clara/ent/cloud/event"
	"clara/ent/cloud/message"
	"clara/ent/cloud/questionwait"
	"clara/ent/cloud/run"
	"clara/ent/cloud/turninput"
	chats "clara/internal/selected/chat/cloud"
	"clara/internal/selected/chat/cloud/checkpoint"
	"clara/internal/selected/chat/cloud/compaction"
	runevents "clara/internal/selected/chat/cloud/events"
	chatlog "clara/internal/selected/chat/cloud/history"
	"clara/internal/selected/chat/cloud/host"
	"clara/internal/selected/chat/cloud/retry"
	turnstate "clara/internal/selected/chat/cloud/turn"
)

func (s *Service) Begin(ctx context.Context, j turnstate.Job) (*checkpoint.State, error) {
	var state *checkpoint.State
	var resumed bool
	err := s.DB.Write(ctx, func(tx *ent.Tx) error {
		chat, err := runevents.LockOwnedConversation(ctx, s.DB, tx, j.Account, j.Conversation)
		if ent.IsNotFound(err) {
			return nil
		}
		if err != nil {
			return err
		}
		current, err := tx.Run.Query().Where(run.IDEQ(j.Turn), run.ConversationIDEQ(j.Conversation), runevents.DispatchableRunState()).Only(ctx)
		if ent.IsNotFound(err) {
			return nil
		}
		if err != nil {
			return err
		}
		blocked, err := runevents.HasUnconfirmedRun(ctx, tx.Client(), j.Conversation)
		if err != nil || blocked {
			return err
		}
		if current.WakeAt > host.Now() || chat.Paused {
			return nil
		}
		waiting, err := tx.QuestionWait.Query().Where(questionwait.TurnIDEQ(j.Turn),
			questionwait.ResolvedAtEQ(0), questionwait.Asynchronous(false), questionwait.DeadlineMsEQ(0)).Exist(ctx)
		if err != nil || waiting {
			return err
		}
		state, err = checkpoint.ReadRunCheckpoint(ctx, tx.Client(), j.Conversation, current.Checkpoint)
		if err != nil {
			return err
		}

		if current.WaitingDeviceID != "" {
			ok, err := s.resumeDesktop(ctx, tx, j, current, state)
			if !ok || err != nil {
				state = nil
				return err
			}
		}
		if chat.Temporary && !state.Temporary {
			state.Temporary, state.TemporaryPersonalization = true, chat.TemporaryPersonalization
		}
		if err := chats.StartPlanClock(ctx, tx, current); err != nil {
			return err
		}
		if current.State == run.StateRunning {
			if err := s.Activity.SettleOpenActivities(ctx, tx, j, state); err != nil {
				return err
			}
			if j.Kind == "ordinary" && current.WakeAt == 0 {
				if err := s.recoverTeam(ctx, tx, j, state); err != nil {
					return err
				}
			}
			if state.Runtime != nil && state.Runtime.WakeAt != 0 {
				if err := s.wakeRuntime(ctx, tx, j, state.Runtime); err != nil {
					return err
				}
			}
			resumed = true
			var pendingOperation string
			if state.Rewrite != nil {
				pendingOperation = state.Rewrite.Operation
			}
			if err := compaction.FinishRunContextOperations(ctx, s.DB, tx, j.Conversation, j.Turn, pendingOperation, "interrupted"); err != nil {
				return err
			}
			if _, err := tx.Event.Delete().Where(event.TurnIDEQ(j.Turn),
				event.KindIn("text.delta", "reasoning.preview", retry.ModelRetryEvent, retry.ModelRetryEndEvent, retry.ModelPartialEvent)).Exec(ctx); err != nil {
				return err
			}
			if current.PlanID != "" {
				if err := chats.PlanChanged(ctx, s.DB, tx, j.Conversation, j.Turn); err != nil {
					return err
				}
			}
			return runevents.InsertEvent(ctx, s.DB, tx, j.Conversation, j.Turn, "resume", "Resumed from a checkpoint")
		}
		resumePlan := false
		if current.PlanID != "" {
			key := chatlog.ApprovalMessageKey(current.ConversationID, current.PlanID)
			hasApproval, err := tx.TurnInput.Query().Where(turninput.TurnIDEQ(current.ID),
				turninput.HasMessageWith(message.KeyEQ(key))).Exist(ctx)
			if err != nil {
				return err
			}
			if !hasApproval {
				state.AppendPlanContinuation(current.ID)
				resumePlan = true
			}
		}
		if err := tx.Run.UpdateOneID(j.Turn).SetState(run.StateRunning).Exec(ctx); err != nil {
			return err
		}
		if !chat.Temporary {
			s.DB.NotifyAccountActivityAfterCommit(tx, chat.AccountID)
		}
		if state.Temporary || resumePlan {
			if err := checkpoint.WriteCheckpoint(ctx, s.DB, tx, j, state); err != nil {
				return err
			}
		}
		return runevents.InsertEvent(ctx, s.DB, tx, j.Conversation, j.Turn, "state", "running")
	})
	if err == nil && state != nil {
		s.Log.DebugContext(ctx, "agent run started", "conversation_id", j.Conversation, "kind", j.Kind, "resumed", resumed)
	}
	return state, err
}
