package projects

import (
	"clara/internal/selected/chat/cloud/host"
	"clara/internal/selected/chat/cloud/workspace"
)

type Service struct {
	*host.Persistence `do:""`
	*host.Storage     `do:""`
	Workspace         *workspace.Service `do:""`
}
