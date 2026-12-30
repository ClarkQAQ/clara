package projects

import (
	"clara/internal/agent/host"
	"clara/internal/agent/workspace"
)

type Service struct {
	*host.Persistence
	*host.Storage
	Workspace *workspace.Service
}
