// Package cache provides bounded, expiring caches for data that can be reloaded.
package cache

import (
	"context"
	"sync/atomic"
	"time"

	"github.com/maypok86/otter/v2"
)

type versionedKey[K comparable] struct {
	key        K
	generation uint64
}

type Cache[K comparable, V any] struct {
	entries    *otter.Cache[versionedKey[K], V]
	generation atomic.Uint64
}

func New[K comparable, V any](policy Policy) *Cache[K, V] {
	return newCache[K, V](policies[policy], nil, nil, nil)
}

// NewWithExpiry caps the policy TTL at each value's absolute expiration.
func NewWithExpiry[K comparable, V any](policy Policy, expiresAt func(V) time.Time) *Cache[K, V] {
	return newCache[K, V](policies[policy], expiresAt, nil, nil)
}

func NewWeighted[K comparable, V any](policy Policy, weigh func(K, V) uint32) *Cache[K, V] {
	return newCache(policies[policy], nil, weigh, nil)
}

func newCache[K comparable, V any](limits limits, expiresAt func(V) time.Time, weigh func(K, V) uint32, clock otter.Clock) *Cache[K, V] {
	expiry := otter.ExpiryWriting[versionedKey[K], V](limits.ttl)
	if expiresAt != nil {
		expiry = otter.ExpiryWritingFunc(func(entry otter.Entry[versionedKey[K], V]) time.Duration {
			return min(limits.ttl, expiresAt(entry.Value).Sub(time.Unix(0, entry.SnapshotAtNano)))
		})
	}
	options := &otter.Options[versionedKey[K], V]{
		MaximumSize: limits.size, MaximumWeight: limits.weight, ExpiryCalculator: expiry, Clock: clock,
	}
	if weigh != nil {
		options.Weigher = func(key versionedKey[K], value V) uint32 {
			return weigh(key.key, value)
		}
	}
	return &Cache[K, V]{entries: otter.Must(options)}
}

func (c *Cache[K, V]) Get(ctx context.Context, key K, load func(context.Context, K) (V, error)) (V, error) {
	for {
		if err := ctx.Err(); err != nil {
			var zero V
			return zero, err
		}
		version := c.version(key)
		value, err := c.entries.Get(ctx, version, otter.LoaderFunc[versionedKey[K], V](func(ctx context.Context, version versionedKey[K]) (V, error) {
			return load(ctx, version.key)
		}))
		if c.generation.Load() == version.generation {
			return value, err
		}
		c.entries.Invalidate(version)
	}
}

func (c *Cache[K, V]) GetIfPresent(key K) (V, bool) {
	version := c.version(key)
	value, ok := c.entries.GetIfPresent(version)
	if ok && c.generation.Load() == version.generation {
		return value, true
	}
	var zero V
	return zero, false
}

func (c *Cache[K, V]) Set(key K, value V) {
	version := c.version(key)
	c.entries.Set(version, value)
	if c.generation.Load() != version.generation {
		c.entries.Invalidate(version)
	}
}

func (c *Cache[K, V]) SetIfAbsent(key K, value V) V {
	version := c.version(key)
	actual, _ := c.entries.SetIfAbsent(version, value)
	if c.generation.Load() != version.generation {
		c.entries.Invalidate(version)
	}
	return actual
}

func (c *Cache[K, V]) Invalidate(key K) {
	c.entries.Invalidate(c.version(key))
}

// InvalidateIf removes the current value only when it matches the predicate.
func (c *Cache[K, V]) InvalidateIf(key K, matches func(V) bool) {
	c.entries.ComputeIfPresent(c.version(key), func(value V) (V, otter.ComputeOp) {
		if matches(value) {
			return value, otter.InvalidateOp
		}
		return value, otter.CancelOp
	})
}

func (c *Cache[K, V]) InvalidateAll() {
	// A load may not have inserted its entry yet. Advancing the generation
	// makes that result unreachable and causes the waiting reader to retry.
	generation := c.generation.Add(1)
	for key := range c.entries.Keys() {
		if key.generation < generation {
			c.entries.Invalidate(key)
		}
	}
}

func (c *Cache[K, V]) Close() {
	c.entries.StopAllGoroutines()
}

func (c *Cache[K, V]) version(key K) versionedKey[K] {
	return versionedKey[K]{key: key, generation: c.generation.Load()}
}
