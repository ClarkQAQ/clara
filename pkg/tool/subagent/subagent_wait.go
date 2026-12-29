package subagent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"clara/pkg/core"
	"clara/pkg/tool"
)

func taskResult(value any, err error) (tool.Result, error) {
	if err != nil {
		return tool.Result{}, err
	}
	raw, err := json.Marshal(value)
	result := tool.TextResult(string(raw))
	if info, ok := value.(Info); ok {
		result.Paged = info.paged
	}
	return result, err
}

func waitTask(ctx context.Context, backend Backend, target string, timeout time.Duration) (tool.Result, error) {
	wait := core.ToolLimitsFrom(ctx).TaskWait
	if timeout > 0 {
		wait = min(wait, timeout)
	}
	info, err := backend.Wait(ctx, target, wait)
	if waitExpired(ctx, err) {
		return pendingTask(target, wait)
	}
	return taskResult(info, err)
}

func waitExpired(ctx context.Context, err error) bool {
	return errors.Is(err, context.DeadlineExceeded) && (ctx.Err() == nil || errors.Is(context.Cause(ctx), core.ErrWaitTimeout))
}

func pendingTask(target string, wait time.Duration) (tool.Result, error) {
	return tool.TextResult(fmt.Sprintf("Wait ended after %s. Continue with clara__subagent__wait for %q. The wait did not cancel the task.", wait, target)), nil
}
