package inspection

import (
	runtimetools "clara/internal/selected/agent/agent/runtime"
	"clara/internal/selected/agent/cloud/toolset"
	chatlog "clara/internal/selected/chat/cloud/history"
	"clara/internal/selected/chat/cloud/host"
	"clara/internal/selected/chat/cloud/prompting"
	"clara/internal/selected/chat/cloud/terminals"
	"clara/internal/selected/chat/cloud/workspace"
	references "clara/internal/selected/knowledge/agent"
)

type Service struct {
	*host.Persistence `do:""`
	*host.Policy      `do:""`
	*host.Models      `do:""`
	*host.ImageKeys   `do:""`
	*host.Storage     `do:""`
	History           *chatlog.Service      `do:""`
	References        *references.Service   `do:""`
	Prompting         *prompting.Service    `do:""`
	Terminals         *terminals.Service    `do:""`
	Runtime           *runtimetools.Service `do:""`
	Tools             *toolset.Service      `do:""`
	Workspace         *workspace.Service    `do:""`
}
