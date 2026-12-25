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
	Ultra      = "ultra"
	Persistent = "persistent"
)

func ValidRuntime(mode string) bool { return mode == "" || mode == Ultra || mode == Persistent }

func HighestEffort[T ~string](levels []T) string {
	for _, level := range []string{"max", "xhigh", "high", "medium", "low", "minimal", "none"} {
		if slices.Contains(levels, T(level)) {
			return level
		}
	}
	return ""
}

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
