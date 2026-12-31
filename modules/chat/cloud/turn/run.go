package turn

import (
	"time"

	mcptools "clara/internal/selected/chat/agent/mcp"
	"clara/internal/selected/chat/agent/subagent/lifecycle"
	"clara/internal/selected/media/agent/recognition"
	"clara/pkg/core"
	"clara/pkg/core/prompt"
	"clara/pkg/tool"
)

// Identity is all the scheduler keeps while a turn is active or stopping.
type Identity struct {
	Turn, Conversation, Account string
	Kind, PlanID                string
}

type Job struct {
	Identity
	Title, Cwd                      string
	ModelAlias, Effort, RuntimeMode string
	Plan, Temporary                 bool
	TemporaryPersonalization        *bool
	Resources
}

// Resources live only for this execution. Recovery rebuilds them from the host.
type Resources struct {
	Suggest         func(*core.SuggestionSource, bool)
	Background      *prompt.BackgroundSummary
	Project         *Project
	ResearchCleanup *lifecycle.ResearchTaskCleanup
	Tick            *TickResidentResult
	Web             []tool.Tool
	MCP             *mcptools.Run
	Documents       *recognition.DocumentSession
	ASR             *recognition.ASRSession
	ImageTimeout    time.Duration
}

func (j Resources) PrivateFilesUsed(privateImages bool) bool {
	return privateImages ||
		j.Documents != nil && j.Documents.PrivateUsed.Load() ||
		j.ASR != nil && j.ASR.PrivateUsed.Load()
}

func (j Job) InPlanMode() bool { return j.Kind == "ordinary" && j.Plan }
