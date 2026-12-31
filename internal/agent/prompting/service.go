package prompting

import (
	runevents "clara/internal/agent/events"
	chatlog "clara/internal/agent/history"
	"clara/internal/agent/host"
	"clara/internal/agent/workspace"
)

type Service struct {
	*host.Persistence `do:""`
	*host.Policy      `do:""`
	*host.Calendars   `do:""`
	*host.Storage     `do:""`
	Events            *runevents.Service `do:""`
	History           *chatlog.Service   `do:""`
	Workspace         *workspace.Service `do:""`
}
