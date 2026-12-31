package conversation

import (
	"clara/internal/selected/chat/cloud/activity"
	"clara/internal/selected/chat/cloud/checkpoint"
	"clara/internal/selected/chat/cloud/compaction"
	chatlog "clara/internal/selected/chat/cloud/history"
	"clara/internal/selected/chat/cloud/host"
	"clara/internal/selected/chat/cloud/scheduler"
	"clara/internal/selected/chat/cloud/suggestions"
	"clara/internal/selected/chat/cloud/terminals"
	"clara/internal/selected/chat/cloud/titles"
	"clara/internal/selected/chat/cloud/workspace"
	references "clara/internal/selected/knowledge/agent"
)

type Service struct {
	ExecutionUnavailable bool
	*host.Persistence    `do:""`
	*host.Policy         `do:""`
	*host.Models         `do:""`
	*host.Storage        `do:""`
	*host.Signals        `do:""`
	Activity             *activity.Service    `do:""`
	Checkpoint           *checkpoint.Service  `do:""`
	Context              *compaction.Service  `do:""`
	History              *chatlog.Service     `do:""`
	References           *references.Service  `do:""`
	Scheduler            *scheduler.Service   `do:""`
	Suggestions          *suggestions.Service `do:""`
	Terminals            *terminals.Service   `do:""`
	Titles               *titles.Service      `do:""`
	Workspace            *workspace.Service   `do:""`
}
