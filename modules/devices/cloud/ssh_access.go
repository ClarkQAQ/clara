package device

import (
	"context"
	"sync"
	"time"

	"clara/internal/apperror"
	"clara/internal/selected/settings/cloud"
)

var ErrSSHDisabled = apperror.New("ssh_disabled", "SSH connections are disabled")

// Each enabled period owns a context. A runner created before a shutdown
// cannot use its cached route after access is restored.
type sshAccess struct {
	mu         sync.Mutex
	ctx        context.Context
	cancel     context.CancelFunc
	disabledAt int64
}

func (s *Service) sshContext() context.Context {
	if s == nil {
		return nil
	}
	s.ssh.mu.Lock()
	defer s.ssh.mu.Unlock()
	return s.ssh.ctx
}

func (s *Service) SSHEnabled() bool {
	return s.sshContext() != nil
}

func (s *Service) SetSSHEnabled(enabled bool) {
	s.ssh.mu.Lock()
	defer s.ssh.mu.Unlock()
	s.setSSHAccess(enabled)
}

func (s *Service) SyncSSHSettings(settings *runtimesettings.Store) {
	if s == nil {
		return
	}
	s.ssh.mu.Lock()
	defer s.ssh.mu.Unlock()
	// Read under the lock so concurrent saves cannot reapply an older revision.
	s.setSSHAccess(settings.Account().SSHEnabled)
}

func (s *Service) setSSHAccess(enabled bool) {
	a := &s.ssh
	if enabled == (a.ctx != nil) {
		return
	}
	if enabled {
		a.ctx, a.cancel = context.WithCancel(context.Background())
	} else {
		a.cancel()
		a.ctx, a.cancel = nil, nil
		a.disabledAt = time.Now().UnixMilli()
	}
	s.monitor.wake()
}

func beginSSH(parent, access context.Context) (context.Context, context.CancelFunc, error) {
	if access == nil || access.Err() != nil {
		return nil, nil, ErrSSHDisabled
	}
	ctx, cancel := context.WithCancel(parent)
	stop := context.AfterFunc(access, cancel)
	return ctx, func() {
		stop()
		cancel()
	}, nil
}
