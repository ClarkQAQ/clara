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
	*host.Persistence
	*host.Policy
	*host.Models
	*host.Delivery
	*host.ImageKeys
	*host.Storage
	Activity      *activity.Service
	Checkpoint    *checkpoint.Service
	Context       *compaction.Service
	Conversations *chats.Service
	Events        *runevents.Service
	References    *references.Service
	Prompting     *prompting.Service
	Recovery      *recovery.Service
	Retry         *retry.Service
	Terminals     *terminals.Service
	Messages      *messaging.Service
	Runtime       *runtimetools.Service
	Subagents     *childtools.Service
	Images        *viewtools.Service
	Tools         *toolset.Service
	Workspace     *workspace.Service
}
