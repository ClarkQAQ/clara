package workers

import (
	"sync"

	"clara/internal/agent/compaction"
	chats "clara/internal/agent/conversation"
	"clara/internal/agent/execution"
	"clara/internal/agent/host"
	"clara/internal/agent/scheduler"
	"clara/internal/agent/suggestions"
	"clara/internal/agent/terminals"
	"clara/internal/agent/titles"
)

type Service struct {
	*host.Persistence
	*host.Signals
	Context         *compaction.Service
	Conversations   *chats.Service
	Execution       *execution.Service
	Scheduler       *scheduler.Service
	Suggestions     *suggestions.Service
	Terminals       *terminals.Service
	Titles          *titles.Service
	personalWorkers sync.WaitGroup
}

func (s *Service) WaitResident() { s.personalWorkers.Wait() }
