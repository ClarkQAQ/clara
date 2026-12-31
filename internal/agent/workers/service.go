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
	*host.Persistence `do:""`
	*host.Signals     `do:""`
	Context           *compaction.Service  `do:""`
	Conversations     *chats.Service       `do:""`
	Execution         *execution.Service   `do:""`
	Scheduler         *scheduler.Service   `do:""`
	Suggestions       *suggestions.Service `do:""`
	Terminals         *terminals.Service   `do:""`
	Titles            *titles.Service      `do:""`
	personalWorkers   sync.WaitGroup
}

func (s *Service) WaitResident() { s.personalWorkers.Wait() }
