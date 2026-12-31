package remote

import (
	"context"
	"sync"

	"clara/internal/selected/devices/cloud"
	corefs "clara/pkg/tool/fs"
)

type sessionKey struct{}

type endpoint struct {
	devices                *device.Service
	account, scheme, alias string
}

type connection struct {
	fs    corefs.FS
	close func() error
}

type session struct {
	ctx    context.Context
	mu     sync.Mutex
	opened map[endpoint]connection
}

// WithSession pins each endpoint for one file operation, including nested transfers.
func WithSession(ctx context.Context) (context.Context, func()) {
	if ctx.Value(sessionKey{}) != nil {
		return ctx, func() {}
	}
	s := &session{ctx: ctx, opened: make(map[endpoint]connection)}
	return context.WithValue(ctx, sessionKey{}, s), s.close
}

func (s *session) close() {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, c := range s.opened {
		_ = c.close()
	}
	s.opened = nil
}

func (e endpoint) open(ctx context.Context) (corefs.FS, func() error, error) {
	if e.scheme == "container" {
		if e.devices == nil || e.devices.Containers == nil {
			return nil, nil, device.ErrInvalid
		}
		return e.devices.Containers.Files(ctx, e.account, e.alias)
	}
	if e.scheme == "device" {
		return e.devices.DesktopFiles(ctx, e.account, e.alias)
	}
	return e.devices.Files(ctx, e.account, e.alias)
}

func Files(ctx context.Context, devices *device.Service, account, scheme, alias string) (corefs.FS, func() error, error) {
	key := endpoint{devices, account, scheme, alias}
	s, _ := ctx.Value(sessionKey{}).(*session)
	if s == nil {
		return key.open(ctx)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}
	if s.opened == nil {
		return nil, nil, context.Canceled
	}
	c, ok := s.opened[key]
	if !ok {
		var err error
		c.fs, c.close, err = key.open(s.ctx)
		if err != nil {
			return nil, nil, err
		}
		s.opened[key] = c
	}
	return c.fs, func() error { return nil }, nil
}
