package scheduler

import (
	"context"

	turnstate "clara/internal/selected/chat/cloud/turn"
)

func (s *Service) Acquire(ctx context.Context, j turnstate.Identity) (context.Context, context.CancelFunc, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.slotAvailable(j.Account) || s.active[j.Turn] != nil || s.runningConversations[j.Conversation] {
		return nil, nil, false
	}
	run, cancel := context.WithCancel(ctx)
	s.active[j.Turn] = cancel
	s.activeAccounts[j.Turn] = j.Account
	s.runningConversations[j.Conversation] = true
	return run, cancel, true
}

// The caller holds mu.
func (s *Service) slotAvailable(account string) bool {
	limits := s.Limits()
	if len(s.active) >= limits.MaxConcurrentTurns {
		return false
	}
	if limits.QuotaConcurrentTurns <= 0 {
		return true
	}
	active := 0
	for _, owner := range s.activeAccounts {
		if owner == account {
			active++
		}
	}
	return active < limits.QuotaConcurrentTurns
}

func (s *Service) Release(j turnstate.Identity, cancel context.CancelFunc) {
	cancel()
	s.mu.Lock()
	delete(s.active, j.Turn)
	delete(s.activeAccounts, j.Turn)
	delete(s.runningConversations, j.Conversation)
	stopping := s.stoppingTurns[j.Turn]
	s.mu.Unlock()
	if stopping.Turn != "" {
		s.settleStoppingTurn(stopping)
	}
	s.Signal()
}
