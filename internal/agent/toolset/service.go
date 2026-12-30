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
	*host.Persistence
	*host.Channels
	*host.AutomationKeys
	Conversations   *chats.Service
	Events          *runevents.Service
	Preferences     *preferences.Service
	AutomationTools *automationtools.Service
	ContextTools    *contexttools.Service
	ImageTools      *imagetools.Service
	Library         *librarytools.Service
	Messages        *messaging.Service
	ModelTools      *modeltools.Service
	Reminders       *remindertools.Service
	ProjectTools    *projecttools.Service
	SessionTools    *sessiontools.Service
	Speech          *speechtools.Service
	Subagents       *childtools.Service
	Usage           *usage.Service
	Workspace       *workspace.Service
}
