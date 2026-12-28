package core

import (
	"context"
	"errors"
	"slices"

	"clara/pkg/model"
)

var ErrOutputTruncated = errors.New("model output was truncated at the length limit; verify prior actions before continuing")

// CompletionError checks the terminal step. Response may contain text from an earlier step.
func (r *AgentResult) CompletionError() error {
	if r == nil {
		return nil
	}
	reason := r.Response.FinishReason
	if len(r.Steps) > 0 {
		reason = r.Steps[len(r.Steps)-1].FinishReason
	}
	if reason == model.FinishReasonLength {
		return ErrOutputTruncated
	}
	return nil
}

const (
	Swarm      = "swarm"
	Persistent = "persistent"
)

func ValidRuntime(mode string) bool { return mode == "" || UsesHighestEffort(mode) }

// NormalizeRuntime upgrades persisted selections without renaming provider effort IDs.
func NormalizeRuntime(mode string) string {
	if mode == "ultra" {
		return Swarm
	}
	return mode
}

// HighestEffort ranks standard levels independently of order. Catalogs with
// provider-specific levels define their own order from lowest to highest.
func HighestEffort[T ~string](levels []T) string {
	order := []string{"", "none", "minimal", "low", "medium", "high", "xhigh", "max"}
	highest := 0
	var last string
	for _, level := range slices.Backward(levels) {
		if last == "" {
			last = string(level)
		}
		rank := slices.Index(order, string(level))
		if rank < 0 {
			return last
		}
		highest = max(highest, rank)
	}
	return order[highest]
}

// RuntimeEffort resolves the main agent's reasoning selection to the model's wire value.
func RuntimeEffort(language model.LanguageModel, mode, effort string) string {
	if !UsesHighestEffort(mode) {
		return effort
	}
	if levels, ok := language.(interface{ ReasoningLevels() []string }); ok {
		return HighestEffort(levels.ReasoningLevels())
	}
	return ""
}

func UsesHighestEffort(mode string) bool { return mode == Swarm || mode == Persistent }

type FinishDecision struct {
	Feedback    string
	Replacement string
}

type FinishReview func(context.Context, []Message, string) (FinishDecision, error)

func deferredPart(p StreamPart) bool {
	switch p.Type {
	case StreamPartTypeTextStart, StreamPartTypeTextDelta, StreamPartTypeTextEnd, StreamPartTypeFinish:
		return true
	case model.StreamPartTypeContent:
		_, ok := model.AsContentType[TextContent](p.Content)
		return ok
	}
	return false
}

func (a *streamAttempt) review(ctx context.Context, opts AgentStreamCall, history []Message) error {
	switch a.response.FinishReason {
	case model.FinishReasonLength:
		if a.providerTool {
			return ErrOutputTruncated
		}
		a.feedback = "The unpublished draft reached the length limit. Produce a shorter complete answer or split the remaining work. Reuse earlier tool results. Never repeat committed actions or operations with unknown outcomes."
		if len(a.rawToolCalls) != 0 {
			a.feedback += " The incomplete local tool calls in this draft were not executed."
		}
	case FinishReasonStop:
		decision, err := opts.BeforeFinish(ctx, history, a.response.Content.Text())
		if err != nil {
			return err
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		a.feedback = decision.Feedback
		if decision.Replacement != "" {
			a.replacement = decision.Replacement
			a.deferred = []StreamPart{
				{Type: StreamPartTypeTextStart, ID: "review"},
				{Type: StreamPartTypeTextDelta, ID: "review", Delta: decision.Replacement},
				{Type: StreamPartTypeTextEnd, ID: "review"},
				a.deferred[len(a.deferred)-1],
			}
		}
	}
	for _, p := range a.deferred {
		if a.feedback != "" {
			if p.Type != StreamPartTypeFinish {
				continue
			}
			p.FinishReason = model.FinishReasonOther
		}
		if opts.OnChunk != nil {
			if err := opts.OnChunk(p); err != nil {
				return err
			}
		}
		var err error
		switch p.Type {
		case StreamPartTypeTextStart:
			if opts.OnTextStart != nil {
				err = opts.OnTextStart(p.ID)
			}
		case StreamPartTypeTextDelta:
			if opts.OnTextDelta != nil {
				err = opts.OnTextDelta(p.ID, p.Delta)
			}
		case StreamPartTypeTextEnd:
			if opts.OnTextEnd != nil {
				err = opts.OnTextEnd(p.ID)
			}
		case StreamPartTypeFinish:
			if opts.OnStreamFinish != nil {
				err = opts.OnStreamFinish(p.Usage, p.FinishReason, p.ProviderMetadata)
			}
		}
		if err != nil {
			return err
		}
	}
	return nil
}
