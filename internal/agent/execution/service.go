package execution

import (
	"clara/internal/agent/activity"
	"clara/internal/agent/checkpoint"
	"clara/internal/agent/compaction"
	chats "clara/internal/agent/conversation"
	runevents "clara/internal/agent/events"
	"clara/internal/agent/host"
	references "clara/internal/agent/knowledge"
	"clara/internal/agent/prompting"
	"clara/internal/agent/recovery"
	"clara/internal/agent/retry"
	"clara/internal/agent/terminals"
	"clara/internal/agent/tools/messaging"
	runtimetools "clara/internal/agent/tools/runtime"
	childtools "clara/internal/agent/tools/subagent"
	viewtools "clara/internal/agent/tools/view"
	"clara/internal/agent/toolset"
	"clara/internal/agent/workspace"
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
