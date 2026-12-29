package transferidle

import (
	"context"
	"time"
)

type timeoutKey struct{}

// WithTimeout carries a channel's idle timeout through storage and transport.
// It does not start a timer. The transfer itself owns that timer.
func WithTimeout(ctx context.Context, timeout time.Duration) context.Context {
	return context.WithValue(ctx, timeoutKey{}, timeout)
}

// Timeout returns the channel override or the current deployment default.
func Timeout(ctx context.Context, fallback time.Duration) time.Duration {
	if t, _ := ctx.Value(timeoutKey{}).(time.Duration); t > 0 {
		return t
	}
	return fallback
}
