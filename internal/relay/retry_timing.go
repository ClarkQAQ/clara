package relay

import (
	"context"
	"sync"
	"sync/atomic"
)

type modelCallKey struct{}

type modelCallTiming struct {
	mu            sync.Mutex
	startedAt     int64
	priorFailedMs int64
	previous      *modelRequestTiming
}

type modelRequestTiming struct {
	startedAt  int64
	finishedAt atomic.Int64
}

// WithModelCall scopes automatic retries to one model invocation.
func WithModelCall(ctx context.Context) context.Context {
	return context.WithValue(ctx, modelCallKey{}, &modelCallTiming{})
}

func beginModelRequest(ctx context.Context, startedAt int64) (retryStartedAt, priorFailedMs int64, finish func(finishedAt int64)) {
	call, _ := ctx.Value(modelCallKey{}).(*modelCallTiming)
	if call == nil {
		return 0, 0, func(int64) {}
	}
	call.mu.Lock()
	defer call.mu.Unlock()
	if previous := call.previous; previous != nil {
		retryStartedAt = call.startedAt
		// A retry can start before the previous in-process HTTP handler returns.
		end := previous.finishedAt.Load()
		if end == 0 || end > startedAt {
			end = startedAt
		}
		call.priorFailedMs += max(0, end-previous.startedAt)
	} else {
		call.startedAt = startedAt
	}
	call.previous = &modelRequestTiming{startedAt: startedAt}
	return retryStartedAt, call.priorFailedMs, call.previous.finishedAt.Store
}
