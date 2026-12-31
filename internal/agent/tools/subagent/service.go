package subagent

import (
	"clara/internal/agent/host"
	references "clara/internal/agent/knowledge"
	"clara/internal/agent/prompting"
	"clara/internal/agent/retry"
	contexttools "clara/internal/agent/tools/context"
	imagetools "clara/internal/agent/tools/image"
	librarytools "clara/internal/agent/tools/library"
	modeltools "clara/internal/agent/tools/model"
	remindertools "clara/internal/agent/tools/reminder"
	"clara/internal/agent/workspace"
)

type Service struct {
	*host.Persistence `do:""`
	*host.ImageKeys   `do:""`
	*host.Storage     `do:""`
	References        *references.Service    `do:""`
	Prompting         *prompting.Service     `do:""`
	Retry             *retry.Service         `do:""`
	ContextTools      *contexttools.Service  `do:""`
	ImageTools        *imagetools.Service    `do:""`
	Library           *librarytools.Service  `do:""`
	ModelTools        *modeltools.Service    `do:""`
	Reminders         *remindertools.Service `do:""`
	Workspace         *workspace.Service     `do:""`
}
