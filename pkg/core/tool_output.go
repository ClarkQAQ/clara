package core

import "context"

type toolOutputKey struct{}

// WithToolOutput routes incremental output without changing the tool's return value.
func WithToolOutput(ctx context.Context, emit func(offset int64, chunk string) error) context.Context {
	return context.WithValue(ctx, toolOutputKey{}, emit)
}

// EmitToolOutput delivers a contiguous UTF-8 fragment at a byte offset within the call.
func EmitToolOutput(ctx context.Context, offset int64, chunk string) error {
	emit, _ := ctx.Value(toolOutputKey{}).(func(int64, string) error)
	if emit == nil || chunk == "" {
		return nil
	}
	return emit(offset, chunk)
}

func (call *AgentStreamCall) outputContext(ctx context.Context, callID string) context.Context {
	if call.OnToolOutput == nil {
		return ctx
	}
	return WithToolOutput(ctx, func(offset int64, chunk string) error {
		return call.OnToolOutput(callID, offset, chunk)
	})
}
