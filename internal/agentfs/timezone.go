package agentfs

import (
	"context"
	"time"
)

type timezoneKey struct{}

func WithTimezone(ctx context.Context, zone *time.Location) context.Context {
	return context.WithValue(ctx, timezoneKey{}, zone)
}

func timezone(ctx context.Context) *time.Location {
	zone, _ := ctx.Value(timezoneKey{}).(*time.Location)
	return zone
}

func inTimezone(ctx context.Context, value time.Time) time.Time {
	if zone := timezone(ctx); zone != nil && !value.IsZero() {
		return value.In(zone)
	}
	return value
}
