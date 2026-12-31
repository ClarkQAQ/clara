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
	*host.Persistence `do:""`
	*host.Policy      `do:""`
	*host.Models      `do:""`
	*host.Storage     `do:""`
	*host.Signals     `do:""`
	Activity          *activity.Service    `do:""`
	Checkpoint        *checkpoint.Service  `do:""`
	Context           *compaction.Service  `do:""`
	History           *chatlog.Service     `do:""`
	References        *references.Service  `do:""`
	Scheduler         *scheduler.Service   `do:""`
	Suggestions       *suggestions.Service `do:""`
	Terminals         *terminals.Service   `do:""`
	Titles            *titles.Service      `do:""`
	Workspace         *workspace.Service   `do:""`
}
