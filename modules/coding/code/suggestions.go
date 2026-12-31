package coding

import (
	"context"
	"log/slog"
	"strings"

	"clara/internal/selected/settings/code"
	"clara/pkg/core"
	"clara/pkg/model"
)

type suggestionTurn struct {
	runID  string
	source *core.SuggestionSource
}

// The caller holds startMu. Only the running agent writes source. The UI
// consumes it once, after Run.Wait has observed the final checkpoint.
func (c *Conversation) startRun(ctx context.Context, call core.AgentStreamCall, suggestions bool) (*core.Run, error) {
	var turn *suggestionTurn
	if suggestions && setting.Enabled(c.CurrentConfig().TUI.PromptSuggestions) {
		turn = &suggestionTurn{}
		call.OnSuggestionSource = func(source *core.SuggestionSource) { turn.source = source }
	}
	ctx = core.WithToolLimits(ctx, c.Host.toolLimits(c.Store))
	run, err := c.Session.Start(ctx, call)
	if err == nil {
		c.cancelSuggestion()
		if turn != nil {
			turn.runID = run.ID
			c.suggestion = turn
		}
	}
	return run, err
}

func (c *Conversation) CancelSuggestion() {
	c.startMu.Lock()
	defer c.startMu.Unlock()
	c.cancelSuggestion()
}

func (c *Conversation) cancelSuggestion() {
	c.suggestion = nil
	if c.stopSuggestion != nil {
		c.stopSuggestion()
		c.stopSuggestion = nil
	}
}

// Suggest starts a background request for a completed user turn, independent
// of the lifetime of its prompt RPC. An empty result restores the placeholder.
func (c *Conversation) Suggest(run *core.Run, deliver func(context.Context, string)) bool {
	c.startMu.Lock()
	defer c.startMu.Unlock()
	turn := c.suggestion
	if turn == nil || turn.runID != run.ID || c.Session.Active() != nil {
		return false
	}
	c.suggestion = nil
	result, err := run.Wait(c.lifetime)
	if err != nil || turn.source == nil || result == nil || result.Response.FinishReason != model.FinishReasonStop ||
		strings.TrimSpace(result.Response.Content.Text()) == "" || c.lifetime.Err() != nil {
		return false
	}
	queue := c.Session.InputQueue()
	if len(queue.Pending)+len(queue.Returned) != 0 || c.Store.Meta().PendingPlan != nil || len(c.Store.PendingQuestions()) != 0 {
		return false
	}
	ctx, cancel := context.WithCancel(c.lifetime)
	c.stopSuggestion = cancel
	c.suggestionJobs.Go(func() {
		defer cancel()
		text, usage, err := turn.source.Predict(ctx)
		if usage != (model.Usage{}) {
			if saveErr := c.Store.RecordSuggestionUsage(context.WithoutCancel(ctx), usage); saveErr != nil {
				slog.Warn("record prompt suggestion usage", "error", saveErr)
			}
		}
		if err != nil {
			text = ""
		}
		if ctx.Err() == nil {
			deliver(ctx, text)
		}
	})
	return true
}
