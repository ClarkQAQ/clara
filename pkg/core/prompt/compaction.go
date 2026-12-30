package prompt

import (
	"context"
	"errors"
	"slices"
	"time"

	"clara/pkg/core"
	modelapi "clara/pkg/model"
)

// Compactor summarizes the completed model-visible history and installs a handoff.
// BudgetTokens is the raw context window. Context contains request-only messages.
type Compactor struct {
	// Reuse Background and Scope for successive steps of the same conversation.
	Policy          *CompactionPolicy
	Background      *BackgroundSummary
	Scope           SummaryScope
	Candidate       *SummaryCandidate
	exactSummary    bool
	interrupted     *savedSummary
	Model           modelapi.LanguageModel
	BudgetBytes     int
	BudgetTokens    int64
	MaxOutputTokens int64
	Context         []modelapi.Message
	// Definitions lets the host measure only the declarations sent to the model.
	Definitions []modelapi.ToolInfo
	// Project applies the model's modality filtering to both budgeting and the summary request.
	Project func([]modelapi.Message) []modelapi.Message
	// Assemble measures the exact request layout, including anchored context.
	Assemble func([]modelapi.Message) ([]modelapi.Message, error)
	// AssembleCompacted assembles a replacement with remapped host context. Each
	// original message boundary (including the end) maps to a replacement index.
	// Budgeting may inspect a provisional replacement before the final one.
	AssembleCompacted func(history []modelapi.Message, anchors []int) ([]modelapi.Message, error)
	// ActiveContextTokens supplies the current window usage, including a known zero.
	ActiveContextTokens *int64
	// PendingFrom marks the first item of an unsent submission. It stays after the handoff.
	PendingFrom *int
	// Transcript restores historical host context for the supplied prefix.
	Transcript func([]modelapi.Message) ([]modelapi.Message, error)
	// SummarySystem overrides the developer prefix for summary requests only.
	// Fit still measures the full system prompt of the foreground request.
	SummarySystem *string
	Instructions  string
	Force         bool
	// Start is called on the foreground path before a blocking summary or installation.
	Start func(context.Context) error
	// OnCompaction brackets actual compaction, including retries and failures.
	OnCompaction func(active bool)
	// MaxRetries overrides the summary request retry policy, including zero.
	MaxRetries *int
	// OnRetry reports a scheduled retry and reports attempt zero when its request starts.
	OnRetry func(context.Context, int, *core.ProviderError, time.Duration)
	// UsageTokens and UsageEstimate calibrate estimates for callers without ActiveContextTokens.
	UsageTokens   int64
	UsageEstimate int64
}

func (c Compactor) completedPrefix(history []modelapi.Message) (int, error) {
	end := len(history)
	if c.PendingFrom != nil {
		end = *c.PendingFrom
		if end < 0 || end > len(history) {
			return 0, errors.New("compaction pending message index is outside history")
		}
	}
	return end, nil
}

func (c Compactor) summarySystem(system string) string {
	if c.SummarySystem != nil {
		return *c.SummarySystem
	}
	return system
}

func (c Compactor) Fit(ctx context.Context, model modelapi.LanguageModel, requestSystem string, history []modelapi.Message, items []core.AgentTool) ([]modelapi.Message, error) {
	system := c.summarySystem(requestSystem)
	definitions := c.Definitions
	measure := func(messages []modelapi.Message, anchors []int) (Estimate, error) {
		if definitions == nil {
			definitions = core.CodeModeDefinitions(items)
		}
		var err error
		if anchors != nil && c.AssembleCompacted != nil {
			messages, err = c.AssembleCompacted(messages, anchors)
		} else if c.Assemble != nil {
			messages, err = c.Assemble(messages)
		}
		if err != nil {
			return Estimate{}, err
		}
		if c.Project != nil {
			messages = c.Project(messages)
		}
		return Measure(requestSystem, append(slices.Clone(c.Context), messages...), definitions)
	}
	end, err := c.completedPrefix(history)
	if err != nil {
		return nil, err
	}
	policy := c.policy()
	if err := policy.Validate(); err != nil {
		return nil, err
	}
	var before Estimate
	if !c.Force && (c.BudgetBytes > 0 || c.BudgetTokens > 0 && c.ActiveContextTokens == nil) {
		before, err = measure(history, nil)
		if err != nil {
			return nil, err
		}
	}
	blocking := c.Reached(before)
	speculate := c.Background != nil && policy.BackgroundTokens > 0 && c.BudgetTokens > 0
	if !speculate && c.Background != nil {
		c.Background.discard()
	}
	startBackground := speculate && (c.tokens(before) > c.BackgroundThreshold() || c.interrupted != nil)
	hasWorker := speculate && c.Background.current.Load() != nil
	if !blocking && !startBackground && !hasWorker && c.Candidate == nil {
		return nil, nil
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if !slices.ContainsFunc(history[:end], summaryHistoryItem) && (!c.Force || c.PendingFrom != nil) {
		return nil, nil
	}
	if end == 0 || !completeTools(history[:end]) {
		if !c.Force {
			return nil, nil
		}
		return nil, errors.New("prompt cannot be compacted safely: empty history or unmatched tool calls")
	}
	if c.Model != nil {
		model = c.Model
	}
	if speculate {
		if c.Force {
			c.Background.discard()
		} else {
			c.Candidate = c.Background.take(blocking, c.Scope, policy, end)
		}
	}
	if !blocking && c.Candidate == nil {
		if !startBackground {
			return nil, nil
		}
		if s := c.interrupted; s != nil && s.End <= end && c.Background.current.Load() == nil {
			if key, _, err := c.summarySnapshot(model, system, history[:s.End]); err == nil && key == s.Identity {
				return nil, c.speculate(ctx, model, system, history, s.End)
			}
			if c.tokens(before) <= c.BackgroundThreshold() {
				return nil, nil
			}
		}
		cut := recentCut(history[:end], policy.KeepRecentTokens)
		if cut == 0 {
			return nil, nil
		}
		return nil, c.speculate(ctx, model, system, history, cut)
	}
	if model == nil {
		return nil, errors.New("compaction model is required")
	}
	active := min(end, activeSubmission(history))
	if boundary, _ := core.HandoffBoundary(history[:end]); boundary != 0 && c.Candidate != nil && c.Candidate.end < boundary {
		c.Candidate.Cancel()
		c.Candidate = nil
	}
	if candidate := c.trySummary(model, system, history[:end]); candidate != nil {
		out, err := c.fitSummary(ctx, history, active, candidate.end, end, candidate.summary, measure)
		if ctx.Err() != nil {
			candidate.Cancel()
			return nil, ctx.Err()
		}
		if err == nil && candidate.apply() {
			candidate.Cancel()
			if c.Start != nil {
				if err := c.Start(ctx); err != nil {
					return nil, err
				}
			}
			return out, nil
		}
		candidate.Cancel()
	}
	if !blocking {
		return nil, nil
	}
	cut := recentCut(history[:end], policy.KeepRecentTokens)
	if cut == 0 {
		// A short window may cross the reserve before it has a usable prefix.
		// Only a hard limit, explicit rewrite or provider rejection takes priority.
		overBytes := c.BudgetBytes > 0 && before.Bytes > c.BudgetBytes
		overWindow := c.BudgetTokens > 0 && c.tokens(before) > c.BudgetTokens
		if !c.Force && !overBytes && !overWindow {
			return nil, nil
		}
		cut = end
	}
	if handoffMessage(history[end-1]) {
		if !c.Force {
			return nil, nil
		}
		// Repeating a manual rewrite without new messages can reuse the
		// existing handoff, including its file and task metadata.
		if c.PendingFrom == nil && c.Instructions == "" {
			if prior := previousHandoff(history[end-1:]); prior != "" {
				return c.fitSummary(ctx, history, active, end, end, prior, measure)
			}
		}
	}
	if c.Start != nil {
		if err := c.Start(ctx); err != nil {
			return nil, err
		}
	}
	if c.OnCompaction != nil {
		c.OnCompaction(true)
		defer c.OnCompaction(false)
	}
	for {
		transcript := history[:cut]
		if c.Transcript != nil {
			transcript, err = c.Transcript(transcript)
			if err != nil {
				return nil, err
			}
		}
		summary, err := c.summarizePrefix(ctx, model, system, core.HandoffMessages(transcript), splitTurn(history, cut))
		if err != nil {
			return nil, err
		}
		out, err := c.fitSummary(ctx, history, active, cut, end, summary, measure)
		if !errors.Is(err, errOverBudget) || cut == end {
			return out, err
		}
		// A single retained tool round can exceed the entire window. Summarize
		// it as a unit, never discard a result the summarizer has not seen.
		cut = end
	}
}

var errOverBudget = errors.New("prompt exceeds budget after compaction")

func (c Compactor) fitSummary(ctx context.Context, history []modelapi.Message, active, end, completed int, summary string, measure func([]modelapi.Message, []int) (Estimate, error)) ([]modelapi.Message, error) {
	remaining := c.policy().KeepRecentTokens
	if end < completed {
		// The original recent messages already follow the handoff.
		remaining = 0
	}
	script, err := core.ScriptCheckpoint(history[:end])
	if err != nil {
		return nil, err
	}
	read, modified := handoffFiles(history[:end])
	list, brief := handoffFileList(read, modified)
	meta := modelapi.MessageMetadata{Kind: "handoff", ScriptState: script, Subagents: core.SubagentHistory(history[:end]), ReadFiles: read, ModifiedFiles: modified}
	for {
		handoff := modelapi.NewUserMessage("Prior conversation handoff:\n" + summary + list)
		handoff.Metadata = &meta
		out, anchors, historicalUsed := compactedHistory(history, active, end, remaining, handoff)
		after, err := measure(out, anchors)
		if err != nil {
			return nil, err
		}
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		overBytes := c.BudgetBytes > 0 && after.Bytes > c.BudgetBytes
		overTokens := c.BudgetTokens > 0 && after.Tokens > c.BudgetTokens
		if !overBytes && !overTokens {
			return out, nil
		}
		if historicalUsed > 0 {
			remaining = historicalUsed / 2
			continue
		}
		if len(list) > len(brief) {
			list = brief
			continue
		}
		return nil, errOverBudget
	}
}

// Follow-ups can extend a live run. Keep its original submission and later steering.
func activeSubmission(history []modelapi.Message) int {
	at := ActiveTurn(history)
	for at > 0 && history[at].Metadata != nil && history[at].Metadata.Kind == "followup" {
		at = ActiveTurn(history[:at])
	}
	return at
}

func handoffMessage(message modelapi.Message) bool {
	if message.Role != modelapi.MessageRoleUser {
		return false
	}
	if message.Metadata != nil {
		return message.Metadata.Kind == "handoff"
	}
	return isLegacyHandoff(message)
}

func completeTools(messages []modelapi.Message) bool {
	pending := make(map[string]bool)
	for _, message := range messages {
		for _, part := range message.Content {
			if call, ok := modelapi.AsMessagePart[modelapi.ToolCallPart](part); ok && !call.ProviderExecuted {
				if call.ToolCallID == "" || pending[call.ToolCallID] {
					return false
				}
				pending[call.ToolCallID] = true
			}
			if result, ok := modelapi.AsMessagePart[modelapi.ToolResultPart](part); ok && !result.ProviderExecuted {
				if !pending[result.ToolCallID] {
					return false
				}
				delete(pending, result.ToolCallID)
			}
		}
	}
	return len(pending) == 0
}
