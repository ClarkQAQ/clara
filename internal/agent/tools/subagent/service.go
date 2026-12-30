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
	*host.Persistence
	*host.ImageKeys
	*host.Storage
	References   *references.Service
	Prompting    *prompting.Service
	Retry        *retry.Service
	ContextTools *contexttools.Service
	ImageTools   *imagetools.Service
	Library      *librarytools.Service
	ModelTools   *modeltools.Service
	Reminders    *remindertools.Service
	Workspace    *workspace.Service
}
