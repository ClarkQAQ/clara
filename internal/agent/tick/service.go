package tick

import (
	"clara/internal/agent/execution"
	"clara/internal/agent/host"
	"clara/internal/agent/prompting"
	"clara/internal/agent/scheduler"
	"clara/internal/agent/toolset"
)

type Service struct {
	*host.Persistence
	*host.Policy
	*host.Models
	*host.Storage
	*host.Signals
	Execution *execution.Service
	Prompting *prompting.Service
	Scheduler *scheduler.Service
	Tools     *toolset.Service
}
