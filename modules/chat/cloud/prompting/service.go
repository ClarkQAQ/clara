package prompting

import (
	runevents "clara/internal/selected/chat/cloud/events"
	"clara/internal/selected/chat/cloud/extension"
	chatlog "clara/internal/selected/chat/cloud/history"
	"clara/internal/selected/chat/cloud/host"
	"clara/internal/selected/chat/cloud/workspace"
)

type Service struct {
	Extra             extension.Tools `do:""`
	*host.Persistence `do:""`
	*host.Policy      `do:""`
	*host.Storage     `do:""`
	Events            *runevents.Service `do:""`
	History           *chatlog.Service   `do:""`
	Workspace         *workspace.Service `do:""`
}
