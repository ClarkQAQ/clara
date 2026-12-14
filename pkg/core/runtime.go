package core

import (
	"context"
	"slices"

	"clara/pkg/model"
)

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
		a.feedback = "The previous output reached its length limit. Split the remaining work into smaller steps and complete the delivery."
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
