package prompting

import (
	runevents "clara/internal/agent/events"
	chatlog "clara/internal/agent/history"
	"clara/internal/agent/host"
	"clara/internal/agent/workspace"
)

type Service struct {
	*host.Persistence
	*host.Policy
	*host.Calendars
	*host.Storage
	Events    *runevents.Service
	History   *chatlog.Service
	Workspace *workspace.Service
}
