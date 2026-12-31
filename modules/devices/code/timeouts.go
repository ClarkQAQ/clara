package deviceagent

import (
	"cmp"
	"context"
	"time"

	"clara/pkg/util/httputil"
)

type Timeouts struct {
	Login, Request time.Duration
}

type timeoutsKey struct{}

func WithTimeouts(ctx context.Context, t Timeouts) context.Context {
	return context.WithValue(ctx, timeoutsKey{}, t)
}

func timeouts(ctx context.Context) Timeouts {
	t, _ := ctx.Value(timeoutsKey{}).(Timeouts)
	t.Login = cmp.Or(t.Login, 5*time.Minute)
	t.Request = cmp.Or(t.Request, httputil.DefaultTimeout)
	return t
}

// RequestTimeout bounds account requests and device handshakes, never tool execution.
func RequestTimeout(ctx context.Context) time.Duration { return timeouts(ctx).Request }
