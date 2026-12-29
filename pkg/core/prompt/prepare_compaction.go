package prompt

import (
	"context"

	"clara/pkg/core"
	"clara/pkg/model"
)

// DefaultContextWindow is the token estimate for models without a declared window.
const DefaultContextWindow = 256 << 10

// PendingInputCount returns the unsent suffix, including batched submissions.
// A resumed step can start with a completed tool round and no pending input.
func PendingInputCount(step core.PrepareStepFunctionOptions) int {
	if step.PendingInputs > 0 {
		return step.PendingInputs
	}
	if len(step.Inputs) != 0 {
		return len(step.Messages) - step.Inputs[0].At
	}
	n := len(step.Messages)
	for n > 0 {
		m := step.Messages[n-1]
		if m.Role != model.MessageRoleUser || !summaryHistoryItem(m) || handoffMessage(m) {
			break
		}
		n--
	}
	return len(step.Messages) - n
}

// FitStep records whether this generation has already used blocking compaction.
// Applying a ready background summary or an unrelated history edit does not count.
func (c Compactor) FitStep(ctx context.Context, m model.LanguageModel, system string, history []model.Message, tools []core.AgentTool) (core.PrepareStepResult, error) {
	result := core.PrepareStepResult{ContextWindow: c.BudgetTokens, MaxOutputTokens: c.MaxOutputTokens}
	notify := c.OnCompaction
	c.OnCompaction = func(active bool) {
		result.Compacted = true
		if notify != nil {
			notify(active)
		}
	}
	replacement, err := c.Fit(ctx, m, system, history, tools)
	result.History = replacement
	return result, err
}

// Prepare applies compaction to an assembled SDK request. The returned history
// and context state must be installed together before dispatch by core.Agent.
func (c Compactor) Prepare(ctx context.Context, step core.PrepareStepFunctionOptions, base string, window, next Window, request []model.Message) (core.PrepareStepResult, error) {
	if limits, ok := step.Model.(interface {
		ModelLimits() (int64, int64, []string)
	}); ok {
		size, output, _ := limits.ModelLimits()
		if c.BudgetTokens == 0 {
			c.BudgetTokens = size
		}
		if c.MaxOutputTokens == 0 {
			c.MaxOutputTokens = output
		}
	}
	if c.BudgetTokens <= 0 {
		c.BudgetTokens = DefaultContextWindow
	}
	if c.Definitions == nil {
		c.Definitions = core.ScriptDefinitions(step.Tools, !step.DisableHandoff)
	}
	route := base
	if step.Model != nil {
		route += "\n" + step.Model.Provider() + "/" + step.Model.Model()
	}
	if c.MaxRetries == nil {
		c.MaxRetries = step.MaxRetries
	}
	c.Background = SessionBackground(step, c.Background)
	if c.Scope == (SummaryScope{}) {
		// The default worker belongs exclusively to this Prepare closure.
		c.Scope = SummaryScope{Conversation: "session", Branch: "current", Source: "sdk"}
		if c.Background != nil && c.Background.session != "" {
			c.Scope.Conversation = c.Background.session
		}
	}
	if !c.Force && c.PendingFrom == nil {
		if n := PendingInputCount(step); n > 0 {
			c.PendingFrom = new(len(step.Messages) - n)
		}
	}
	c.Force = c.Force || step.RecoverContext
	observe := func(w *Window, messages []model.Message) PrefixReport {
		if c.Project != nil {
			messages = c.Project(messages)
		}
		return w.Observe(messages, c.Definitions, route)
	}
	report := observe(&next, request)
	if c.ActiveContextTokens == nil {
		c.ActiveContextTokens = window.CalibratedTokens(report)
	}
	c.Transcript = next.Prefix
	c.Assemble = func(history []model.Message) ([]model.Message, error) {
		return next.render(history, ""), nil
	}
	var mapped Window
	c.AssembleCompacted = func(messages []model.Message, anchors []int) ([]model.Message, error) {
		var err error
		mapped, err = next.Remap(messages, anchors)
		if err != nil {
			return nil, err
		}
		return mapped.render(messages, ""), nil
	}
	c.RestoreSummary(window)
	result, err := c.FitStep(ctx, step.Model, base, step.Messages, step.Tools)
	if err != nil {
		return core.PrepareStepResult{}, err
	}
	if result.History != nil {
		request, next = mapped.render(result.History, base), mapped
		observe(&next, request)
	}
	result.Messages, result.RecordUsage = request, c.UsageRecorder(next)
	result.ContextState, err = c.Checkpoint(next)
	return result, err
}
