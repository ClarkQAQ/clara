// Package agent wires Cloud conversations, execution and tool services.
package agent

import (
	"log/slog"

	"clara/internal/agent/activity"
	automations "clara/internal/agent/automation"
	"clara/internal/agent/checkpoint"
	"clara/internal/agent/compaction"
	chats "clara/internal/agent/conversation"
	runevents "clara/internal/agent/events"
	"clara/internal/agent/execution"
	chatlog "clara/internal/agent/history"
	"clara/internal/agent/host"
	"clara/internal/agent/inspection"
	references "clara/internal/agent/knowledge"
	"clara/internal/agent/media"
	"clara/internal/agent/preferences"
	"clara/internal/agent/projects"
	"clara/internal/agent/prompting"
	"clara/internal/agent/recovery"
	"clara/internal/agent/retry"
	"clara/internal/agent/scheduler"
	chatsearch "clara/internal/agent/search"
	"clara/internal/agent/subscriptions"
	"clara/internal/agent/suggestions"
	"clara/internal/agent/terminals"
	heartbeat "clara/internal/agent/tick"
	"clara/internal/agent/titles"
	automationtools "clara/internal/agent/tools/automation"
	contexttools "clara/internal/agent/tools/context"
	imagetools "clara/internal/agent/tools/image"
	librarytools "clara/internal/agent/tools/library"
	"clara/internal/agent/tools/messaging"
	modeltools "clara/internal/agent/tools/model"
	projecttools "clara/internal/agent/tools/project"
	"clara/internal/agent/tools/recognition"
	remindertools "clara/internal/agent/tools/reminder"
	runtimetools "clara/internal/agent/tools/runtime"
	sessiontools "clara/internal/agent/tools/session"
	speechtools "clara/internal/agent/tools/speech"
	childtools "clara/internal/agent/tools/subagent"
	ticktools "clara/internal/agent/tools/tick"
	viewtools "clara/internal/agent/tools/view"
	"clara/internal/agent/toolset"
	"clara/internal/agent/usage"
	"clara/internal/agent/workers"
	"clara/internal/agent/workspace"
	"clara/internal/blob"
	"clara/internal/device"
	store "clara/internal/store/cloud"
	"clara/pkg/model"
)

type Service struct {
	*host.Persistence
	*host.Policy
	*host.Models
	*host.Delivery
	*host.Channels
	*host.AutomationKeys
	*host.ImageKeys
	*host.Calendars
	*host.Storage
	*host.Signals
	Activity        *activity.Service
	Automation      *automations.Service
	AutomationTools *automationtools.Service
	Checkpoint      *checkpoint.Service
	Context         *compaction.Service
	ContextTools    *contexttools.Service
	Conversations   *chats.Service
	Events          *runevents.Service
	Execution       *execution.Service
	History         *chatlog.Service
	ImageTools      *imagetools.Service
	Images          *viewtools.Service
	Inspection      *inspection.Service
	Library         *librarytools.Service
	Media           *media.Service
	Messages        *messaging.Service
	ModelTools      *modeltools.Service
	ProjectTools    *projecttools.Service
	Preferences     *preferences.Service
	Projects        *projects.Service
	Prompting       *prompting.Service
	Recognition     *recognition.Service
	Recovery        *recovery.Service
	References      *references.Service
	Reminders       *remindertools.Service
	Retry           *retry.Service
	Runtime         *runtimetools.Service
	Scheduler       *scheduler.Service
	Search          *chatsearch.Service
	SessionTools    *sessiontools.Service
	Speech          *speechtools.Service
	Subagents       *childtools.Service
	Subscriptions   *subscriptions.Service
	Suggestions     *suggestions.Service
	Terminals       *terminals.Service
	TickTools       *ticktools.Service
	Ticks           *heartbeat.Service
	Titles          *titles.Service
	Tools           *toolset.Service
	Usage           *usage.Service
	Workers         *workers.Service
	Workspace       *workspace.Service
}

// New assembles a Cloud host. Bind providers and delivery callbacks before starting workers.
func New(database *store.Store, blobs *blob.Store, devices *device.Service, language model.LanguageModel, limit int, logger *slog.Logger) *Service {
	if logger == nil {
		logger = slog.Default()
	}
	s := &Service{
		Persistence:    &host.Persistence{DB: database, Log: logger},
		Policy:         &host.Policy{MaxTurns: limit},
		Models:         &host.Models{Model: language},
		Delivery:       &host.Delivery{},
		Channels:       &host.Channels{},
		AutomationKeys: &host.AutomationKeys{},
		ImageKeys:      &host.ImageKeys{},
		Calendars:      &host.Calendars{},
		Storage:        &host.Storage{Blobs: blobs, Devices: devices},
		Signals:        &host.Signals{Wake: make(chan struct{}, 1), TitleWake: make(chan struct{}, 1), TickWake: make(chan struct{}, 1), PersonalWake: make(chan struct{}, 1)},
	}
	s.Activity = &activity.Service{Persistence: s.Persistence, Storage: s.Storage}
	s.Checkpoint = &checkpoint.Service{Persistence: s.Persistence}
	s.History = &chatlog.Service{Persistence: s.Persistence, Storage: s.Storage}
	s.Events = &runevents.Service{Persistence: s.Persistence}
	s.Retry = &retry.Service{Persistence: s.Persistence, Events: s.Events}
	s.Context = compaction.New(s.Persistence, s.Policy, s.Models, s.Signals, s.History, s.Retry)
	s.References = &references.Service{Persistence: s.Persistence, Storage: s.Storage}
	s.Scheduler = scheduler.New(s.Persistence, s.Policy, s.Signals, s.Context)
	s.Suggestions = suggestions.New(s.Persistence, s.Signals)
	s.Preferences = &preferences.Service{DB: database, ClearSuggestions: s.Suggestions.Clear}
	s.Terminals = &terminals.Service{Persistence: s.Persistence, Storage: s.Storage}
	s.Titles = &titles.Service{
		Persistence: s.Persistence,
		Policy:      s.Policy,
		Models:      s.Models,
		Signals:     s.Signals,
	}
	s.Workspace = &workspace.Service{Persistence: s.Persistence, Storage: s.Storage}
	s.Conversations = &chats.Service{
		Persistence: s.Persistence,
		Policy:      s.Policy,
		Models:      s.Models,
		Storage:     s.Storage,
		Signals:     s.Signals,
		Activity:    s.Activity,
		Checkpoint:  s.Checkpoint,
		Context:     s.Context,
		History:     s.History,
		References:  s.References,
		Scheduler:   s.Scheduler,
		Suggestions: s.Suggestions,
		Terminals:   s.Terminals,
		Titles:      s.Titles,
		Workspace:   s.Workspace,
	}
	s.Automation = &automations.Service{
		Persistence:    s.Persistence,
		AutomationKeys: s.AutomationKeys,
		Storage:        s.Storage,
		Signals:        s.Signals,
		Conversations:  s.Conversations,
	}
	s.Prompting = &prompting.Service{
		Persistence: s.Persistence,
		Policy:      s.Policy,
		Calendars:   s.Calendars,
		Storage:     s.Storage,
		Events:      s.Events,
		History:     s.History,
		Workspace:   s.Workspace,
	}
	s.Reminders = &remindertools.Service{Calendars: s.Calendars}
	s.Recovery = &recovery.Service{Persistence: s.Persistence, Policy: s.Policy}
	s.Subscriptions = &subscriptions.Service{
		Persistence:   s.Persistence,
		Policy:        s.Policy,
		Channels:      s.Channels,
		Storage:       s.Storage,
		Signals:       s.Signals,
		Conversations: s.Conversations,
	}
	s.TickTools = &ticktools.Service{Policy: s.Policy, Subscriptions: s.Subscriptions}
	s.Messages = &messaging.Service{
		Persistence: s.Persistence,
		Delivery:    s.Delivery,
		Storage:     s.Storage,
		TickTools:   s.TickTools,
	}
	s.Runtime = &runtimetools.Service{Persistence: s.Persistence, Events: s.Events}
	s.Search = &chatsearch.Service{Persistence: s.Persistence, Storage: s.Storage}
	s.ContextTools = &contexttools.Service{Search: s.Search}
	s.ImageTools = &imagetools.Service{
		Persistence: s.Persistence,
		Channels:    s.Channels,
		Storage:     s.Storage,
		Workspace:   s.Workspace,
	}
	s.Library = &librarytools.Service{Storage: s.Storage}
	s.ModelTools = &modeltools.Service{Models: s.Models}
	s.Subagents = &childtools.Service{
		Persistence:  s.Persistence,
		ImageKeys:    s.ImageKeys,
		Storage:      s.Storage,
		References:   s.References,
		Prompting:    s.Prompting,
		Retry:        s.Retry,
		ContextTools: s.ContextTools,
		ImageTools:   s.ImageTools,
		Library:      s.Library,
		ModelTools:   s.ModelTools,
		Reminders:    s.Reminders,
		Workspace:    s.Workspace,
	}
	s.Images = &viewtools.Service{
		Persistence: s.Persistence,
		Storage:     s.Storage,
		Activity:    s.Activity,
		Workspace:   s.Workspace,
	}
	s.AutomationTools = &automationtools.Service{Persistence: s.Persistence, Automation: s.Automation}
	s.Projects = &projects.Service{Persistence: s.Persistence, Storage: s.Storage, Workspace: s.Workspace}
	s.ProjectTools = &projecttools.Service{Persistence: s.Persistence, Projects: s.Projects}
	s.SessionTools = &sessiontools.Service{
		Persistence:   s.Persistence,
		Storage:       s.Storage,
		Conversations: s.Conversations,
	}
	s.Speech = &speechtools.Service{
		Persistence: s.Persistence,
		Channels:    s.Channels,
		Storage:     s.Storage,
	}
	s.Usage = &usage.Service{Persistence: s.Persistence, Storage: s.Storage}
	s.Tools = &toolset.Service{
		Persistence:     s.Persistence,
		Channels:        s.Channels,
		AutomationKeys:  s.AutomationKeys,
		Conversations:   s.Conversations,
		Events:          s.Events,
		Preferences:     s.Preferences,
		AutomationTools: s.AutomationTools,
		ContextTools:    s.ContextTools,
		ImageTools:      s.ImageTools,
		Library:         s.Library,
		Messages:        s.Messages,
		ModelTools:      s.ModelTools,
		Reminders:       s.Reminders,
		ProjectTools:    s.ProjectTools,
		SessionTools:    s.SessionTools,
		Speech:          s.Speech,
		Subagents:       s.Subagents,
		Usage:           s.Usage,
		Workspace:       s.Workspace,
	}
	s.Execution = &execution.Service{
		Persistence:   s.Persistence,
		Policy:        s.Policy,
		Models:        s.Models,
		Delivery:      s.Delivery,
		ImageKeys:     s.ImageKeys,
		Storage:       s.Storage,
		Activity:      s.Activity,
		Checkpoint:    s.Checkpoint,
		Context:       s.Context,
		Conversations: s.Conversations,
		Events:        s.Events,
		References:    s.References,
		Prompting:     s.Prompting,
		Recovery:      s.Recovery,
		Retry:         s.Retry,
		Terminals:     s.Terminals,
		Messages:      s.Messages,
		Runtime:       s.Runtime,
		Subagents:     s.Subagents,
		Images:        s.Images,
		Tools:         s.Tools,
		Workspace:     s.Workspace,
	}
	s.Inspection = &inspection.Service{
		Persistence: s.Persistence,
		Policy:      s.Policy,
		Models:      s.Models,
		ImageKeys:   s.ImageKeys,
		Storage:     s.Storage,
		History:     s.History,
		References:  s.References,
		Prompting:   s.Prompting,
		Terminals:   s.Terminals,
		Runtime:     s.Runtime,
		Tools:       s.Tools,
		Workspace:   s.Workspace,
	}
	s.Media = &media.Service{
		Channels:   s.Channels,
		Storage:    s.Storage,
		ImageTools: s.ImageTools,
		Speech:     s.Speech,
	}
	s.Ticks = &heartbeat.Service{
		Persistence: s.Persistence,
		Policy:      s.Policy,
		Models:      s.Models,
		Storage:     s.Storage,
		Signals:     s.Signals,
		Execution:   s.Execution,
		Prompting:   s.Prompting,
		Scheduler:   s.Scheduler,
		Tools:       s.Tools,
	}
	s.Recognition = &recognition.Service{Channels: s.Channels}
	s.Workers = &workers.Service{
		Persistence:   s.Persistence,
		Signals:       s.Signals,
		Context:       s.Context,
		Conversations: s.Conversations,
		Execution:     s.Execution,
		Scheduler:     s.Scheduler,
		Suggestions:   s.Suggestions,
		Terminals:     s.Terminals,
		Titles:        s.Titles,
	}
	s.Scheduler.FinishStoppedTurn = s.Execution.FinishStoppedTurn
	return s
}
