package scheduler

import (
	"context"
	"fmt"
	"time"

	ent "clara/ent/cloud"
	"clara/ent/cloud/run"
	"clara/internal/logging"
	runevents "clara/internal/selected/chat/cloud/events"
	turnstate "clara/internal/selected/chat/cloud/turn"
)

func (s *Service) CancelStoppingTurn(j turnstate.Identity) {
	s.mu.Lock()
	s.stoppingTurns[j.Turn] = j
	cancel := s.active[j.Turn]
	s.mu.Unlock()
	if cancel != nil {
		cancel()
	} else {
		s.settleStoppingTurn(j)
	}
}

func (s *Service) settleStoppingTurn(j turnstate.Identity) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	wait := time.AfterFunc(s.Settings.Limits().PersistTimeout, cancel)
	defer wait.Stop()
	if err := s.finalizeStoppedTurn(ctx, j, wait); err != nil {
		s.Log.ErrorContext(logging.WithRunID(ctx, j.Turn), "agent stop finalization failed", "conversation_id", j.Conversation, "error_type", fmt.Sprintf("%T", err))
		return
	}
	s.mu.Lock()
	delete(s.stoppingTurns, j.Turn)
	s.mu.Unlock()
	s.Signal()
}

func (s *Service) finalizeStoppedTurn(ctx context.Context, j turnstate.Identity, wait *time.Timer) error {
	return s.DB.Write(ctx, func(tx *ent.Tx) error {
		if _, err := s.DB.LockAccount(ctx, tx, j.Account); err != nil {
			return ent.MaskNotFound(err)
		}
		if _, err := runevents.LockOwnedConversation(ctx, s.DB, tx, j.Account, j.Conversation); err != nil {
			return ent.MaskNotFound(err)
		}
		// Bound lock contention, but let a large checkpoint finish once we own the conversation.
		if wait != nil {
			wait.Stop()
		}
		current, err := tx.Run.Query().Where(run.IDEQ(j.Turn), run.ConversationIDEQ(j.Conversation), run.StateEQ(run.StateStopping)).Only(ctx)
		if err != nil {
			return ent.MaskNotFound(err)
		}
		if s.FinishStoppedTurn == nil {
			return nil
		}
		return s.FinishStoppedTurn(ctx, tx, j, current)
	})
}

func (s *Service) RecoverStoppingTurns(ctx context.Context) error {
	rows, err := s.DB.Run.Query().Where(run.StateEQ(run.StateStopping)).WithConversation().All(ctx)
	if err != nil {
		return err
	}
	for _, row := range rows {
		j := turnstate.Identity{Turn: row.ID, Conversation: row.ConversationID, Account: row.Edges.Conversation.AccountID, Kind: string(row.Kind)}
		if err := s.finalizeStoppedTurn(ctx, j, nil); err != nil {
			return err
		}
	}
	return nil
}

func (s *Service) RetryStoppingWork() {
	s.mu.Lock()
	var ready []turnstate.Identity
	for turn, j := range s.stoppingTurns {
		if s.active[turn] == nil {
			ready = append(ready, j)
		}
	}
	s.mu.Unlock()
	for _, j := range ready {
		s.settleStoppingTurn(j)
	}
	s.Context.RetryStopping()
}
