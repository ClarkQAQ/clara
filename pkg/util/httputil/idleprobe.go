package httputil

import (
	"context"
	"sync"
	"time"
)

// IdleProbe checks one shared connection. Call Begin and End around each
// operation, including the lifetime of its response stream.
type IdleProbe struct {
	mu       sync.Mutex
	active   int
	sequence uint64
	expired  bool
	ping     <-chan error
}

func (p *IdleProbe) Begin() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.expired {
		return false
	}
	p.sequence++
	p.active++
	return true
}

func (p *IdleProbe) End() {
	p.mu.Lock()
	p.active--
	p.mu.Unlock()
}

// Healthy runs on one monitor goroutine. Authorization is checked even while
// busy. A failed probe can retire the link only if it stayed idle throughout.
func (p *IdleProbe) Healthy(ctx context.Context, timeout time.Duration, verify, ping func(context.Context) error) bool {
	p.mu.Lock()
	sequence, idle := p.sequence, p.active == 0
	p.mu.Unlock()
	wait, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	var err error
	if verify != nil {
		err = verify(wait)
	}
	if ctx.Err() != nil {
		return false
	}
	p.mu.Lock()
	idle = idle && sequence == p.sequence && p.active == 0
	p.mu.Unlock()
	if !idle {
		select {
		case <-p.ping:
			p.ping = nil
		default:
		}
		return true
	}
	if err == nil {
		// Canceling a WebSocket write closes the whole connection. Only bound
		// the wait and keep at most one ping outstanding until it completes.
		if p.ping == nil {
			done := make(chan error, 1)
			go func() { done <- ping(ctx) }()
			p.ping = done
		}
		select {
		case err = <-p.ping:
			p.ping = nil
		case <-wait.Done():
			err = wait.Err()
		}
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if err != nil && sequence == p.sequence && p.active == 0 {
		p.expired = true
	}
	return !p.expired && ctx.Err() == nil
}
