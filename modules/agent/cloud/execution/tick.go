package execution

import (
	"context"
	"errors"

	ent "clara/ent/cloud"
	"clara/ent/cloud/residentagent"
	"clara/ent/cloud/residentevent"
	"clara/ent/cloud/submission"
	chats "clara/internal/selected/chat/cloud"
	turnstate "clara/internal/selected/chat/cloud/turn"
	accounting "clara/internal/selected/chat/cloud/usage"
	"clara/pkg/model"
)

var ErrTickYield = errors.New("foreground input is ready")

// A heartbeat owns a separate context, so foreground input stays queued until
// the worker releases its slot. Never abandon a batch with external effects.
func (s *Service) checkTickForeground(ctx context.Context, j turnstate.Job) error {
	if j.Tick == nil || j.Tick.EffectStarted {
		return nil
	}
	return s.DB.Read(ctx, func(tx *ent.Tx) error {
		chat, err := tx.Conversation.Get(ctx, j.Conversation)
		if err != nil || chat.Paused || chat.QueuePaused {
			return err
		}
		queued, err := tx.Submission.Query().Where(chats.QueuedSubmissions(chat.ID)...).
			Where(submission.ModeEQ(submission.ModeSteer), submission.RoleEQ("user")).Exist(ctx)
		if err != nil {
			return err
		}
		if !queued {
			queued, err = tx.ResidentEvent.Query().Where(residentevent.HasAgentWith(residentagent.ConversationIDEQ(chat.ID)),
				residentevent.RunIDEQ(""), residentevent.DeliveredEQ(false), residentevent.KindEQ("channel"),
				residentevent.MessageIDNEQ(""), chats.WithoutResidentSubmission()).Exist(ctx)
			if err != nil {
				return err
			}
		}
		if queued {
			return ErrTickYield
		}
		return nil
	})
}

// A yielded step never reaches OnStepFinish. Account for its model usage once,
// including when foreground input arrived during an earlier read-only batch.
func (s *Service) checkTickTools(ctx context.Context, j turnstate.Job, usage model.Usage, first bool) error {
	if err := s.checkTickForeground(ctx, j); !errors.Is(err, ErrTickYield) {
		return err
	}
	if err := s.DB.Write(ctx, func(tx *ent.Tx) error {
		if _, err := s.DB.LockAccount(ctx, tx, j.Account); err != nil {
			return err
		}
		if first {
			if err := accounting.RecordContextUsage(ctx, tx, j, usage); err != nil {
				return err
			}
		}
		return accounting.RecordUsage(ctx, tx, j.Account, usage)
	}); err != nil {
		return err
	}
	return ErrTickYield
}
