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
	*host.Persistence
	*host.Policy
	*host.Models
	*host.ImageKeys
	*host.Storage
	History    *chatlog.Service
	References *references.Service
	Prompting  *prompting.Service
	Terminals  *terminals.Service
	Runtime    *runtimetools.Service
	Tools      *toolset.Service
	Workspace  *workspace.Service
}
