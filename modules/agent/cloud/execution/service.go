package execution

import (
	runtimetools "clara/internal/selected/agent/agent/runtime"
	childtools "clara/internal/selected/agent/agent/subagent"
	viewtools "clara/internal/selected/agent/agent/view"
	"clara/internal/selected/agent/cloud/recovery"
	"clara/internal/selected/agent/cloud/toolset"
	"clara/internal/selected/channels/agent"
	chats "clara/internal/selected/chat/cloud"
	"clara/internal/selected/chat/cloud/activity"
	"clara/internal/selected/chat/cloud/checkpoint"
	"clara/internal/selected/chat/cloud/compaction"
	runevents "clara/internal/selected/chat/cloud/events"
	"clara/internal/selected/chat/cloud/host"
	"clara/internal/selected/chat/cloud/prompting"
	"clara/internal/selected/chat/cloud/retry"
	"clara/internal/selected/chat/cloud/terminals"
	"clara/internal/selected/chat/cloud/workspace"
	references "clara/internal/selected/knowledge/agent"
)

type Service struct {
	*host.Persistence `do:""`
	*host.Policy      `do:""`
	*host.Models      `do:""`
	*host.Delivery    `do:""`
	*host.ImageKeys   `do:""`
	*host.Storage     `do:""`
	Activity          *activity.Service     `do:""`
	Checkpoint        *checkpoint.Service   `do:""`
	Context           *compaction.Service   `do:""`
	Conversations     *chats.Service        `do:""`
	Events            *runevents.Service    `do:""`
	References        *references.Service   `do:""`
	Prompting         *prompting.Service    `do:""`
	Recovery          *recovery.Service     `do:""`
	Retry             *retry.Service        `do:""`
	Terminals         *terminals.Service    `do:""`
	Messages          *messaging.Service    `do:""`
	Runtime           *runtimetools.Service `do:""`
	Subagents         *childtools.Service   `do:""`
	Images            *viewtools.Service    `do:""`
	Tools             *toolset.Service      `do:""`
	Workspace         *workspace.Service    `do:""`
}
