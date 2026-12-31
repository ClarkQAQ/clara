package view

import (
	"clara/internal/selected/chat/cloud/activity"
	"clara/internal/selected/chat/cloud/host"
	"clara/internal/selected/chat/cloud/workspace"
)

type Service struct {
	*host.Persistence `do:""`
	*host.Storage     `do:""`
	Activity          *activity.Service  `do:""`
	Workspace         *workspace.Service `do:""`
}
