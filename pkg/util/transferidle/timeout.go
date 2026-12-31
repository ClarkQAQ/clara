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

type uploadKey struct{}

// WithUploadTimeout limits forwarded writes without changing reads or RPCs
// issued from the same request.
func WithUploadTimeout(ctx context.Context, timeout time.Duration) context.Context {
	return context.WithValue(ctx, uploadKey{}, timeout)
}

func UploadTimeout(ctx context.Context, fallback time.Duration) time.Duration {
	if t, _ := ctx.Value(uploadKey{}).(time.Duration); t > 0 {
		fallback = t
	}
	return Timeout(ctx, fallback)
}
