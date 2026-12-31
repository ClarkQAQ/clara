package view

import (
	"clara/internal/agent/activity"
	"clara/internal/agent/host"
	"clara/internal/agent/workspace"
)

type Service struct {
	*host.Persistence `do:""`
	*host.Storage     `do:""`
	Activity          *activity.Service  `do:""`
	Workspace         *workspace.Service `do:""`
}
