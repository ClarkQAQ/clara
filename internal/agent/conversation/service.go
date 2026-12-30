package conversation

import (
	"clara/internal/agent/activity"
	"clara/internal/agent/checkpoint"
	"clara/internal/agent/compaction"
	chatlog "clara/internal/agent/history"
	"clara/internal/agent/host"
	references "clara/internal/agent/knowledge"
	"clara/internal/agent/scheduler"
	"clara/internal/agent/suggestions"
	"clara/internal/agent/terminals"
	"clara/internal/agent/titles"
	"clara/internal/agent/workspace"
)

type Service struct {
	*host.Persistence
	*host.Policy
	*host.Models
	*host.Storage
	*host.Signals
	Activity    *activity.Service
	Checkpoint  *checkpoint.Service
	Context     *compaction.Service
	History     *chatlog.Service
	References  *references.Service
	Scheduler   *scheduler.Service
	Suggestions *suggestions.Service
	Terminals   *terminals.Service
	Titles      *titles.Service
	Workspace   *workspace.Service
}
