package cache

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

type manualClock struct {
	nanos atomic.Int64
}

func (c *manualClock) NowNano() int64 { return c.nanos.Load() }

func (*manualClock) Tick(time.Duration) <-chan time.Time { return nil }

func TestExpiryUsesWriteTime(t *testing.T) {
	t.Parallel()
	clock := &manualClock{}
	clock.nanos.Store(time.Now().UnixNano())
	entries := newCache[string, int](Policy{TTL: time.Minute, Size: 2}, nil, clock)
	t.Cleanup(entries.Close)
	entries.Set("policy", 1)
	clock.nanos.Add(int64(59 * time.Second))
	if _, ok := entries.GetIfPresent("policy"); !ok {
		t.Fatal("entry expired early")
	}
	clock.nanos.Add(int64(time.Second))
	if _, ok := entries.GetIfPresent("policy"); ok {
		t.Fatal("cache hits extended the write TTL")
	}
}

func TestCapacityEvictsBySizeOrWeight(t *testing.T) {
	t.Parallel()
	counted := New[int, int](Policy{TTL: time.Minute, Size: 3})
	weighted := NewWeighted(Policy{TTL: time.Minute, Weight: 12}, func(_ int, value int) uint32 {
		return uint32(value)
	})
	t.Cleanup(counted.Close)
	t.Cleanup(weighted.Close)

	for key := range 30 {
		counted.Set(key, key)
		weighted.Set(key, 4+key%5)
	}
	counted.entries.CleanUp()
	weighted.entries.CleanUp()
	size, weight := 0, 0
	for range counted.entries.Values() {
		size++
	}
	for value := range weighted.entries.Values() {
		weight += value
	}
	if size == 0 || size > 3 || weight == 0 || weight > 12 {
		t.Fatalf("counted size %d, weighted total %d", size, weight)
	}
}

func TestGetCoalescesAndRetriesAfterInvalidation(t *testing.T) {
	for _, bulk := range []bool{false, true} {
		name := "point"
		if bulk {
			name = "all"
		}
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				entries := New[string, string](Policy{TTL: time.Minute, Size: 2})
				defer entries.Close()
				started := make(chan struct{})
				release := make(chan struct{})
				var calls atomic.Int32
				load := func(context.Context, string) (string, error) {
					if calls.Add(1) == 1 {
						close(started)
						<-release
						return "old", nil
					}
					return "new", nil
				}

				for range 2 {
					go func() {
						value, err := entries.Get(t.Context(), "account", load)
						if err != nil || value != "new" {
							t.Errorf("load returned %q, %v", value, err)
						}
					}()
				}
				<-started
				synctest.Wait()
				if calls.Load() != 1 {
					t.Fatalf("parallel misses started %d loads", calls.Load())
				}
				if bulk {
					entries.InvalidateAll()
				} else {
					entries.Invalidate("account")
				}
				close(release)
				synctest.Wait()

				value, ok := entries.GetIfPresent("account")
				if !ok || value != "new" || calls.Load() != 2 {
					t.Fatalf("after invalidation got %q, %t and %d loads", value, ok, calls.Load())
				}
			})
		})
	}
}

func TestGetRetriesErrorsAndHonorsCancellation(t *testing.T) {
	t.Parallel()
	entries := New[string, string](Policy{TTL: time.Minute, Size: 2})
	t.Cleanup(entries.Close)

	failed := errors.New("load failed")
	_, err := entries.Get(t.Context(), "account", func(context.Context, string) (string, error) {
		return "", failed
	})
	if !errors.Is(err, failed) {
		t.Fatalf("got %v, want %v", err, failed)
	}
	if _, ok := entries.GetIfPresent("account"); ok {
		t.Fatal("failed load was cached")
	}

	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	entries.Set("account", "cached")
	_, err = entries.Get(ctx, "account", func(context.Context, string) (string, error) {
		t.Fatal("canceled request started a load")
		return "", nil
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled request returned %v", err)
	}
}
