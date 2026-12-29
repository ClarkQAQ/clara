package httputil

import (
	"context"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

func TestIdleProbeStaleFailure(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		var p IdleProbe
		var calls atomic.Int32
		ping := func(ctx context.Context) error {
			calls.Add(1)
			<-ctx.Done()
			return ctx.Err()
		}
		go func() {
			time.Sleep(time.Second)
			if !p.Begin() {
				t.Error("new call rejected")
			}
			p.End()
		}()
		if !p.Healthy(ctx, 2*time.Second, nil, ping) || !p.Begin() {
			t.Fatal("stale probe retired a link with intervening activity")
		}
		if !p.Healthy(ctx, time.Second, nil, ping) {
			t.Fatal("active link disconnected")
		}
		p.End()
		if p.Healthy(ctx, time.Second, nil, ping) || p.Begin() || calls.Load() != 1 {
			t.Fatalf("idle link retained or overlapping probes: %d", calls.Load())
		}
	})
}
