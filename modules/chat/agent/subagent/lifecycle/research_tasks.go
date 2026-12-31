package lifecycle

import (
	"context"
	"errors"
	"sync"

	"clara/pkg/model"
	"clara/pkg/tool"
	"clara/pkg/tool/subagent"
)

type ResearchTaskCleanup struct {
	ctx     context.Context
	cancel  context.CancelFunc
	workers sync.WaitGroup
}

func NewResearchTaskCleanup(ctx context.Context) *ResearchTaskCleanup {
	ctx, cancel := context.WithCancel(context.WithoutCancel(ctx))
	return &ResearchTaskCleanup{ctx: ctx, cancel: cancel}
}

func (c *ResearchTaskCleanup) Run(ctx context.Context, closeTask func(context.Context) (tool.Result, error)) (tool.Result, error) {
	var result tool.Result
	var err error
	done := make(chan struct{})
	c.workers.Go(func() {
		defer close(done)
		result, err = closeTask(c.ctx)
	})
	select {
	case <-done:
		return result, err
	case <-ctx.Done():
		return tool.Result{}, ctx.Err()
	}
}

func (c *ResearchTaskCleanup) Finish(ctx context.Context, err error) {
	// A stop can win a checkpoint transaction before its context is signaled.
	if ctx.Err() != nil || errors.Is(err, context.Canceled) {
		c.workers.Wait()
	}
	c.cancel()
}

func (c *ResearchTaskCleanup) CloseAgent(tasks *subagent.Scope) tool.Tool {
	closeAgent := subagent.CloseAgent(tasks)
	return tool.WithRun(closeAgent, func(ctx context.Context, call model.ToolCall) (tool.Result, error) {
		return c.Run(ctx, func(cleanup context.Context) (tool.Result, error) {
			return closeAgent.Run(cleanup, call)
		})
	})
}
