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
	"github.com/samber/do/v2"
)

type Service struct {
	*host.Persistence    `do:""`
	*host.Policy         `do:""`
	*host.Models         `do:""`
	*host.Delivery       `do:""`
	*host.Channels       `do:""`
	*host.AutomationKeys `do:""`
	*host.ImageKeys      `do:""`
	*host.Calendars      `do:""`
	*host.Storage        `do:""`
	*host.Signals        `do:""`
	Activity             *activity.Service        `do:""`
	Automation           *automations.Service     `do:""`
	AutomationTools      *automationtools.Service `do:""`
	Checkpoint           *checkpoint.Service      `do:""`
	Context              *compaction.Service      `do:""`
	ContextTools         *contexttools.Service    `do:""`
	Conversations        *chats.Service           `do:""`
	Events               *runevents.Service       `do:""`
	Execution            *execution.Service       `do:""`
	History              *chatlog.Service         `do:""`
	ImageTools           *imagetools.Service      `do:""`
	Images               *viewtools.Service       `do:""`
	Inspection           *inspection.Service      `do:""`
	Media                *media.Service           `do:""`
	Messages             *messaging.Service       `do:""`
	ModelTools           *modeltools.Service      `do:""`
	Preferences          *preferences.Service     `do:""`
	Projects             *projects.Service        `do:""`
	Prompting            *prompting.Service       `do:""`
	Recognition          *recognition.Service     `do:""`
	References           *references.Service      `do:""`
	Reminders            *remindertools.Service   `do:""`
	Scheduler            *scheduler.Service       `do:""`
	Search               *chatsearch.Service      `do:""`
	SessionTools         *sessiontools.Service    `do:""`
	Speech               *speechtools.Service     `do:""`
	Subagents            *childtools.Service      `do:""`
	Subscriptions        *subscriptions.Service   `do:""`
	Suggestions          *suggestions.Service     `do:""`
	Terminals            *terminals.Service       `do:""`
	Ticks                *heartbeat.Service       `do:""`
	Titles               *titles.Service          `do:""`
	Tools                *toolset.Service         `do:""`
	Usage                *usage.Service           `do:""`
	Workers              *workers.Service         `do:""`
	Workspace            *workspace.Service       `do:""`
}

// New assembles a Cloud host. Bind providers and delivery callbacks before starting workers.
func New(database *store.Store, blobs *blob.Store, devices *device.Service, language model.LanguageModel, limit int, logger *slog.Logger) *Service {
	if logger == nil {
		logger = slog.Default()
	}
	i := do.New(Register)
	do.ProvideValue(i, database)
	do.ProvideValue(i, &host.Storage{Blobs: blobs, Devices: devices})
	do.ProvideValue(i, &host.Policy{MaxTurns: limit})
	do.ProvideValue(i, new(host.Channels))
	do.ProvideValue(i, new(host.AutomationKeys))
	do.ProvideValue(i, new(host.ImageKeys))
	do.ProvideValue(i, new(host.Calendars))
	do.ProvideValue(i, logger)
	s := do.MustInvoke[*Service](i)
	s.Model = language
	return s
}

// Register installs the Agent services in the Cloud process or a standalone host.
// The caller provides persistence inputs, policy, storage and channel resources.
func Register(i do.Injector) {
	do.Provide(i, do.InvokeStruct[*host.Persistence])
	do.ProvideValue(i, new(host.Models))
	do.ProvideValue(i, new(host.Delivery))
	do.ProvideValue(i, &host.Signals{
		Wake: make(chan struct{}, 1), TitleWake: make(chan struct{}, 1),
		TickWake: make(chan struct{}, 1), PersonalWake: make(chan struct{}, 1),
	})

	do.Provide(i, do.InvokeStruct[*activity.Service])
	do.Provide(i, do.InvokeStruct[*automations.Service])
	do.Provide(i, do.InvokeStruct[*automationtools.Service])
	do.Provide(i, do.InvokeStruct[*chatlog.Service])
	do.Provide(i, do.InvokeStruct[*chats.Service])
	do.Provide(i, do.InvokeStruct[*chatsearch.Service])
	do.Provide(i, do.InvokeStruct[*checkpoint.Service])
	do.Provide(i, do.InvokeStruct[*childtools.Service])
	do.Provide(i, do.InvokeStruct[*contexttools.Service])
	do.Provide(i, do.InvokeStruct[*execution.Service])
	do.Provide(i, do.InvokeStruct[*heartbeat.Service])
	do.Provide(i, do.InvokeStruct[*imagetools.Service])
	do.Provide(i, do.InvokeStruct[*inspection.Service])
	do.Provide(i, do.InvokeStruct[*librarytools.Service])
	do.Provide(i, do.InvokeStruct[*media.Service])
	do.Provide(i, do.InvokeStruct[*messaging.Service])
	do.Provide(i, do.InvokeStruct[*modeltools.Service])
	do.Provide(i, do.InvokeStruct[*projects.Service])
	do.Provide(i, do.InvokeStruct[*projecttools.Service])
	do.Provide(i, do.InvokeStruct[*prompting.Service])
	do.Provide(i, do.InvokeStruct[*recognition.Service])
	do.Provide(i, do.InvokeStruct[*recovery.Service])
	do.Provide(i, do.InvokeStruct[*references.Service])
	do.Provide(i, do.InvokeStruct[*remindertools.Service])
	do.Provide(i, do.InvokeStruct[*retry.Service])
	do.Provide(i, do.InvokeStruct[*runevents.Service])
	do.Provide(i, do.InvokeStruct[*runtimetools.Service])
	do.Provide(i, do.InvokeStruct[*sessiontools.Service])
	do.Provide(i, do.InvokeStruct[*speechtools.Service])
	do.Provide(i, do.InvokeStruct[*subscriptions.Service])
	do.Provide(i, do.InvokeStruct[*terminals.Service])
	do.Provide(i, do.InvokeStruct[*ticktools.Service])
	do.Provide(i, do.InvokeStruct[*titles.Service])
	do.Provide(i, do.InvokeStruct[*toolset.Service])
	do.Provide(i, do.InvokeStruct[*usage.Service])
	do.Provide(i, do.InvokeStruct[*viewtools.Service])
	do.Provide(i, do.InvokeStruct[*workers.Service])
	do.Provide(i, do.InvokeStruct[*workspace.Service])

	do.Provide(i, func(i do.Injector) (*compaction.Service, error) {
		return compaction.New(do.MustInvoke[*host.Persistence](i), do.MustInvoke[*host.Policy](i),
			do.MustInvoke[*host.Models](i), do.MustInvoke[*host.Signals](i),
			do.MustInvoke[*chatlog.Service](i), do.MustInvoke[*retry.Service](i)), nil
	})
	do.Provide(i, func(i do.Injector) (*scheduler.Service, error) {
		return scheduler.New(do.MustInvoke[*host.Persistence](i), do.MustInvoke[*host.Policy](i),
			do.MustInvoke[*host.Signals](i), do.MustInvoke[*compaction.Service](i)), nil
	})
	do.Provide(i, func(i do.Injector) (*suggestions.Service, error) {
		return suggestions.New(do.MustInvoke[*host.Persistence](i), do.MustInvoke[*host.Signals](i)), nil
	})
	do.Provide(i, func(i do.Injector) (*preferences.Service, error) {
		return &preferences.Service{DB: do.MustInvoke[*store.Store](i), ClearSuggestions: do.MustInvoke[*suggestions.Service](i).Clear}, nil
	})
	do.Provide(i, func(i do.Injector) (*Service, error) {
		s, err := do.InvokeStruct[*Service](i)
		if err != nil {
			return nil, err
		}
		// Execution depends on the scheduler through conversations.
		s.Scheduler.FinishStoppedTurn = s.Execution.FinishStoppedTurn
		return s, nil
	})
}
