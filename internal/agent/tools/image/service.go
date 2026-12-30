package image

import (
	"clara/internal/agent/host"
	"clara/internal/agent/workspace"
)

type Service struct {
	*host.Persistence
	*host.Channels
	*host.Storage
	Workspace *workspace.Service
}
