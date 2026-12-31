package workers

import (
	"sync"

	"clara/internal/selected/agent/cloud/execution"
	chats "clara/internal/selected/chat/cloud"
	"clara/internal/selected/chat/cloud/compaction"
	"clara/internal/selected/chat/cloud/host"
	"clara/internal/selected/chat/cloud/scheduler"
	"clara/internal/selected/chat/cloud/suggestions"
	"clara/internal/selected/chat/cloud/terminals"
	"clara/internal/selected/chat/cloud/titles"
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
