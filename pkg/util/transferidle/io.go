package transferidle

import (
	"context"
	"time"
)

// During bounds one blocking transfer operation. The interrupt must release
// only the file or stream that owns this operation. No timer runs while a
// consumer processes already received bytes or while the receiver commits.
func During(ctx context.Context, idle time.Duration, interrupt func(), transfer func() (int, error)) (int, error) {
	if !Owned(ctx) && idle > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, idle)
		defer cancel()
	}
	if err := context.Cause(ctx); err != nil {
		return 0, err
	}
	stop := context.AfterFunc(ctx, interrupt)
	defer stop()
	for {
		n, err := transfer()
		if cause := context.Cause(ctx); cause != nil {
			return n, cause
		}
		if n != 0 || err != nil {
			return n, err
		}
	}
}
