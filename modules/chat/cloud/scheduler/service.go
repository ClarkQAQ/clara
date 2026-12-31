package scheduler

import (
	"context"
	"sync"

	ent "clara/ent/cloud"
	"clara/internal/selected/chat/cloud/compaction"
	"clara/internal/selected/chat/cloud/host"
	turnstate "clara/internal/selected/chat/cloud/turn"
)

type Service struct {
	*host.Persistence
	*host.Policy
	*host.Signals
	Context              *compaction.Service
	mu                   sync.Mutex
	runningConversations map[string]bool
	active               map[string]context.CancelFunc
	activeAccounts       map[string]string
	stoppingTurns        map[string]turnstate.Identity
	FinishStoppedTurn    func(context.Context, *ent.Tx, turnstate.Identity, *ent.Run) error
}

func (s *Service) Available() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.Limits().MaxConcurrentTurns - len(s.active)
}

func New(persistence *host.Persistence, policy *host.Policy, signals *host.Signals, contexts *compaction.Service) *Service {
	return &Service{
		Persistence:          persistence,
		Policy:               policy,
		Signals:              signals,
		Context:              contexts,
		runningConversations: make(map[string]bool),
		active:               make(map[string]context.CancelFunc),
		activeAccounts:       make(map[string]string),
		stoppingTurns:        make(map[string]turnstate.Identity),
	}
}
