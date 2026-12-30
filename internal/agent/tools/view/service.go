package view

import (
	"clara/internal/agent/activity"
	"clara/internal/agent/host"
	"clara/internal/agent/workspace"
)

type Service struct {
	*host.Persistence
	*host.Storage
	Activity  *activity.Service
	Workspace *workspace.Service
}
