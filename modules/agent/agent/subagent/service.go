package subagent

import (
	contexttools "clara/internal/selected/agent/agent/context"
	"clara/internal/selected/chat/cloud/extension"
	"clara/internal/selected/chat/cloud/host"
	"clara/internal/selected/chat/cloud/prompting"
	"clara/internal/selected/chat/cloud/retry"
	"clara/internal/selected/chat/cloud/workspace"
	references "clara/internal/selected/knowledge/agent"
	imagetools "clara/internal/selected/media/agent/image"
	modeltools "clara/internal/selected/models/agent"
	librarytools "clara/internal/selected/storage/agent"
)

type Service struct {
	Extra             extension.Tools `do:""`
	*host.Persistence `do:""`
	*host.ImageKeys   `do:""`
	*host.Storage     `do:""`
	References        *references.Service   `do:""`
	Prompting         *prompting.Service    `do:""`
	Retry             *retry.Service        `do:""`
	ContextTools      *contexttools.Service `do:""`
	ImageTools        *imagetools.Service   `do:""`
	Library           *librarytools.Service `do:""`
	ModelTools        *modeltools.Service   `do:""`
	Workspace         *workspace.Service    `do:""`
}
