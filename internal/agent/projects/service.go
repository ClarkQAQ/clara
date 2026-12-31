package projects

import (
	"clara/internal/agent/host"
	"clara/internal/agent/workspace"
)

type Service struct {
	*host.Persistence `do:""`
	*host.Storage     `do:""`
	Workspace         *workspace.Service `do:""`
}
