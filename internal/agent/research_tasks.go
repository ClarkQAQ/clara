package agent

import (
	"context"
	"errors"
	"sync"

	"clara-code/pkg/model"
	"clara-code/pkg/tool"
)

type researchTaskCleanup struct {
	ctx     context.Context
	cancel  context.CancelFunc
	workers sync.WaitGroup
}

func newResearchTaskCleanup(ctx context.Context) *researchTaskCleanup {
	ctx, cancel := context.WithCancel(context.WithoutCancel(ctx))
	return &researchTaskCleanup{ctx: ctx, cancel: cancel}
}

func (c *researchTaskCleanup) run(ctx context.Context, closeTask func(context.Context) (tool.Result, error)) (tool.Result, error) {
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

func (c *researchTaskCleanup) finish(ctx context.Context, err error) {
	// A stop can win a checkpoint transaction before its context is signaled.
	if ctx.Err() != nil || errors.Is(err, context.Canceled) {
		c.workers.Wait()
	}
	c.cancel()
}

func (c *researchTaskCleanup) closeAgent(tasks *tool.TaskScope) tool.Tool {
	closeAgent := tool.CloseAgent(tasks)
	return callTool{Tool: closeAgent, invoke: func(ctx context.Context, call model.ToolCall) (tool.Result, error) {
		return c.run(ctx, func(cleanup context.Context) (tool.Result, error) {
			return closeAgent.Run(cleanup, call)
		})
	}}
}
