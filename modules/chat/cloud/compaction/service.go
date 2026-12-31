package compaction

import (
	"context"
	"sync"

	chatlog "clara/internal/selected/chat/cloud/history"
	"clara/internal/selected/chat/cloud/host"
	"clara/internal/selected/chat/cloud/retry"
)

type Service struct {
	*host.Persistence
	*host.Policy
	*host.Models
	*host.Signals
	History          *chatlog.Service
	Retry            *retry.Service
	mu               sync.Mutex
	stoppingContexts map[string]string
	contextCancels   map[string]context.CancelFunc
	contextWorkers   sync.WaitGroup
	contextClosing   bool
	summaries        map[string]*Summary
}

func (s *Service) ActiveSummary(id string) *Summary {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.summaries[id]
}
func (s *Service) Wait() { s.contextWorkers.Wait() }

func New(persistence *host.Persistence, policy *host.Policy, models *host.Models, signals *host.Signals, history *chatlog.Service, retries *retry.Service) *Service {
	return &Service{
		Persistence:      persistence,
		Policy:           policy,
		Models:           models,
		Signals:          signals,
		History:          history,
		Retry:            retries,
		stoppingContexts: make(map[string]string),
		contextCancels:   make(map[string]context.CancelFunc),
		summaries:        make(map[string]*Summary),
	}
}
