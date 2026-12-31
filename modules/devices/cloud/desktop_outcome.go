package device

import (
	"context"
	"errors"
	"sync"

	"clara/internal/apperror"
	corefs "clara/pkg/tool/fs"
)

const (
	DesktopNotDispatched    = "device_not_dispatched"
	DesktopOutcomeUnknown   = "device_outcome_unknown"
	DesktopReadIncomplete   = "device_read_incomplete"
	DesktopOutputIncomplete = "device_output_incomplete"
	DesktopSessionChanged   = "device_session_changed"
	DesktopPaused           = "device_paused"
)

type DesktopIdentity struct{ ID, Session string }

type DesktopFailure struct {
	DesktopIdentity
	Reason string
}

// Keep transport evidence separate from command output and model-supplied text.
// A batch may contain parallel reads. A missing acknowledgement takes priority.
type DesktopMonitor struct {
	// OnMutation brackets transport of a command or write. Missing final
	// acknowledgements leave the operation open for crash recovery.
	OnMutation func(context.Context, bool) error

	mu        sync.Mutex
	sessions  map[string]string
	failure   DesktopFailure
	attempted bool
}

type monitorKey struct{}

func MonitorDesktops(ctx context.Context, pin *DesktopIdentity) (context.Context, *DesktopMonitor) {
	m := &DesktopMonitor{sessions: make(map[string]string)}
	if pin != nil {
		m.sessions[pin.ID] = pin.Session
	}
	return context.WithValue(ctx, monitorKey{}, m), m
}

func ObserveDesktops(ctx context.Context, desktops []Desktop) {
	m, _ := ctx.Value(monitorKey{}).(*DesktopMonitor)
	if m == nil {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, d := range desktops {
		if m.sessions[d.ID] == "" {
			m.sessions[d.ID] = d.SessionID
		}
	}
}

func (m *DesktopMonitor) Failure() DesktopFailure {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.failure.Reason == DesktopNotDispatched && m.attempted {
		// A compound tool already issued a device operation. Its whole input
		// is no longer proven safe to resume as an unissued request.
		return DesktopFailure{}
	}
	return m.failure
}

func (m *DesktopMonitor) ResetBatch() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.failure, m.attempted = DesktopFailure{}, false
}

func markDesktopAttempt(ctx context.Context) {
	if m, _ := ctx.Value(monitorKey{}).(*DesktopMonitor); m != nil {
		m.mu.Lock()
		m.attempted = true
		m.mu.Unlock()
	}
}

func desktopSession(ctx context.Context, id string) string {
	m, _ := ctx.Value(monitorKey{}).(*DesktopMonitor)
	if m == nil {
		return ""
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.sessions[id]
}

func desktopFailure(ctx context.Context, id, reason string, cause error) error {
	if m, _ := ctx.Value(monitorKey{}).(*DesktopMonitor); m != nil {
		m.mu.Lock()
		if m.failure.Reason == "" || reason == DesktopOutcomeUnknown {
			m.failure = DesktopFailure{DesktopIdentity{id, m.sessions[id]}, reason}
		}
		m.mu.Unlock()
	}
	message := reason + ": " + cause.Error()
	switch reason {
	case DesktopOutcomeUnknown:
		cause = errors.Join(cause, corefs.ErrOutcomeUnknown)
		message += ". The request may have run. Verify its effects before continuing. Do not repeat it."
	case DesktopNotDispatched:
		message += ". The request was not sent. Keep the original device and directory."
	}
	return apperror.Wrap(cause, reason, message, nil)
}

func (s *Service) DesktopReady(account, id, session string) bool {
	if s == nil {
		return false
	}
	l := s.desktops.lookup(desktopKey{account, id})
	if l == nil || l.session != session {
		return false
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.enabled && l.ctx.Err() == nil
}
