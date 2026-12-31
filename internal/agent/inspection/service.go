package inspection

import (
	chatlog "clara/internal/agent/history"
	"clara/internal/agent/host"
	references "clara/internal/agent/knowledge"
	"clara/internal/agent/prompting"
	"clara/internal/agent/terminals"
	runtimetools "clara/internal/agent/tools/runtime"
	"clara/internal/agent/toolset"
	"clara/internal/agent/workspace"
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
