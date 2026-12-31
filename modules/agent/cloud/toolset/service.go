package toolset

import (
	contexttools "clara/internal/selected/agent/agent/context"
	projecttools "clara/internal/selected/agent/agent/project"
	sessiontools "clara/internal/selected/agent/agent/session"
	childtools "clara/internal/selected/agent/agent/subagent"
	automationtools "clara/internal/selected/automation/agent"
	"clara/internal/selected/channels/agent"
	chats "clara/internal/selected/chat/cloud"
	runevents "clara/internal/selected/chat/cloud/events"
	"clara/internal/selected/chat/cloud/extension"
	"clara/internal/selected/chat/cloud/host"
	"clara/internal/selected/chat/cloud/usage"
	"clara/internal/selected/chat/cloud/workspace"
	imagetools "clara/internal/selected/media/agent/image"
	speechtools "clara/internal/selected/media/agent/speech"
	modeltools "clara/internal/selected/models/agent"
	"clara/internal/selected/settings/cloud/preferences"
	librarytools "clara/internal/selected/storage/agent"
)

type Service struct {
	Extra                extension.Tools `do:""`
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
	ProjectTools         *projecttools.Service    `do:""`
	SessionTools         *sessiontools.Service    `do:""`
	Speech               *speechtools.Service     `do:""`
	Subagents            *childtools.Service      `do:""`
	Usage                *usage.Service           `do:""`
	Workspace            *workspace.Service       `do:""`
}
