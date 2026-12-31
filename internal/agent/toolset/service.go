package toolset

import (
	chats "clara/internal/agent/conversation"
	runevents "clara/internal/agent/events"
	"clara/internal/agent/host"
	"clara/internal/agent/preferences"
	automationtools "clara/internal/agent/tools/automation"
	contexttools "clara/internal/agent/tools/context"
	imagetools "clara/internal/agent/tools/image"
	librarytools "clara/internal/agent/tools/library"
	"clara/internal/agent/tools/messaging"
	modeltools "clara/internal/agent/tools/model"
	projecttools "clara/internal/agent/tools/project"
	remindertools "clara/internal/agent/tools/reminder"
	sessiontools "clara/internal/agent/tools/session"
	speechtools "clara/internal/agent/tools/speech"
	childtools "clara/internal/agent/tools/subagent"
	"clara/internal/agent/usage"
	"clara/internal/agent/workspace"
)

type Service struct {
	*host.Persistence    `do:""`
	*host.Channels       `do:""`
	*host.AutomationKeys `do:""`
	Conversations        *chats.Service           `do:""`
	Events               *runevents.Service       `do:""`
	Preferences          *preferences.Service     `do:""`
	AutomationTools      *automationtools.Service `do:""`
	ContextTools         *contexttools.Service    `do:""`
	ImageTools           *imagetools.Service      `do:""`
	Library              *librarytools.Service    `do:""`
	Messages             *messaging.Service       `do:""`
	ModelTools           *modeltools.Service      `do:""`
	Reminders            *remindertools.Service   `do:""`
	ProjectTools         *projecttools.Service    `do:""`
	SessionTools         *sessiontools.Service    `do:""`
	Speech               *speechtools.Service     `do:""`
	Subagents            *childtools.Service      `do:""`
	Usage                *usage.Service           `do:""`
	Workspace            *workspace.Service       `do:""`
}
