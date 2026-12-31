// Package services wires conversations and history independently of Agent execution.
package services

import (
	"context"

	v1 "clara/internal/rpc/cloud/v1"
	automations "clara/internal/selected/automation/cloud"
	"clara/internal/selected/channels/agent"
	chats "clara/internal/selected/chat/cloud"
	"clara/internal/selected/chat/cloud/activity"
	"clara/internal/selected/chat/cloud/checkpoint"
	"clara/internal/selected/chat/cloud/compaction"
	runevents "clara/internal/selected/chat/cloud/events"
	chatlog "clara/internal/selected/chat/cloud/history"
	"clara/internal/selected/chat/cloud/host"
	"clara/internal/selected/chat/cloud/projects"
	"clara/internal/selected/chat/cloud/retry"
	"clara/internal/selected/chat/cloud/scheduler"
	chatsearch "clara/internal/selected/chat/cloud/search"
	"clara/internal/selected/chat/cloud/subscriptions"
	"clara/internal/selected/chat/cloud/suggestions"
	"clara/internal/selected/chat/cloud/terminals"
	"clara/internal/selected/chat/cloud/titles"
	"clara/internal/selected/chat/cloud/usage"
	"clara/internal/selected/chat/cloud/workspace"
	references "clara/internal/selected/knowledge/agent"
	"clara/internal/selected/media/agent"
	imagetools "clara/internal/selected/media/agent/image"
	"clara/internal/selected/media/agent/recognition"
	speechtools "clara/internal/selected/media/agent/speech"
	ticktools "clara/internal/selected/personal-agent/agent"
	"clara/internal/selected/settings/cloud/preferences"
	store "clara/internal/store/cloud"
	"github.com/samber/do/v2"
)

type Worker interface{ Run(context.Context) }
type Inspector interface {
	Inspect(context.Context, string, *v1.GetConversationContextRequest) (*v1.GetConversationContextResponse, error)
	ToolCallPage(context.Context, string, string, int64, int64) (activity.ToolActivity, activity.ToolActivity, bool, error)
}
type Services struct {
	*host.Persistence    `do:""`
	*host.Policy         `do:""`
	*host.Models         `do:""`
	*host.Delivery       `do:""`
	*host.Channels       `do:""`
	*host.AutomationKeys `do:""`
	*host.ImageKeys      `do:""`
	*host.Storage        `do:""`
	*host.Signals        `do:""`
	Activity             *activity.Service      `do:""`
	Automation           *automations.Service   `do:""`
	Checkpoint           *checkpoint.Service    `do:""`
	Context              *compaction.Service    `do:""`
	Conversations        *chats.Service         `do:""`
	Events               *runevents.Service     `do:""`
	History              *chatlog.Service       `do:""`
	Media                *media.Service         `do:""`
	Messages             *messaging.Service     `do:""`
	Preferences          *preferences.Service   `do:""`
	Projects             *projects.Service      `do:""`
	Recognition          *recognition.Service   `do:""`
	References           *references.Service    `do:""`
	Scheduler            *scheduler.Service     `do:""`
	Search               *chatsearch.Service    `do:""`
	Speech               *speechtools.Service   `do:""`
	Subscriptions        *subscriptions.Service `do:""`
	Suggestions          *suggestions.Service   `do:""`
	Terminals            *terminals.Service     `do:""`
	Titles               *titles.Service        `do:""`
	Usage                *usage.Service         `do:""`
	Workspace            *workspace.Service     `do:""`
	Inspection           Inspector
	Workers, Ticks       Worker
}

func Register(i do.Injector) {
	do.Provide(i, do.InvokeStruct[*ticktools.Service])
	do.Provide(i, do.InvokeStruct[*host.Persistence])
	do.ProvideValue(i, new(host.Models))
	do.ProvideValue(i, new(host.Delivery))
	do.ProvideValue(i, &host.Signals{
		Wake: make(chan struct{}, 1), TitleWake: make(chan struct{}, 1),
		TickWake: make(chan struct{}, 1), PersonalWake: make(chan struct{}, 1),
	})

	do.Provide(i, do.InvokeStruct[*activity.Service])
	do.Provide(i, do.InvokeStruct[*automations.Service])
	do.Provide(i, do.InvokeStruct[*chatlog.Service])
	do.Provide(i, do.InvokeStruct[*chats.Service])
	do.Provide(i, do.InvokeStruct[*chatsearch.Service])
	do.Provide(i, do.InvokeStruct[*checkpoint.Service])
	do.Provide(i, do.InvokeStruct[*media.Service])
	do.Provide(i, do.InvokeStruct[*imagetools.Service])
	do.Provide(i, do.InvokeStruct[*messaging.Service])
	do.Provide(i, do.InvokeStruct[*projects.Service])
	do.Provide(i, do.InvokeStruct[*recognition.Service])
	do.Provide(i, do.InvokeStruct[*references.Service])
	do.Provide(i, do.InvokeStruct[*retry.Service])
	do.Provide(i, do.InvokeStruct[*runevents.Service])
	do.Provide(i, do.InvokeStruct[*speechtools.Service])
	do.Provide(i, do.InvokeStruct[*subscriptions.Service])
	do.Provide(i, do.InvokeStruct[*terminals.Service])
	do.Provide(i, do.InvokeStruct[*titles.Service])
	do.Provide(i, do.InvokeStruct[*usage.Service])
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

	do.Provide(i, do.InvokeStruct[*Services])
}
