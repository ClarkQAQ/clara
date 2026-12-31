package server

import (
	"context"
	"sync"
	"time"

	v1 "clara/internal/rpc/cloud/v1"
	"clara/internal/selected/models/cloud/api"
)

type authorizationKey struct{ account, kind, id string }
type authorizationAttempt struct {
	cancel  context.CancelFunc
	readers int
	mu      sync.Mutex
	changed chan struct{}
	login   *v1.CodexLogin
	wechat  string
	done    bool
	err     error
}

// Tabs observing the same attempt share one provider exchange. The last
// subscriber cancels the exchange on navigation or disconnect.
func (s *endpoints) watchAuthorization(ctx context.Context, account, kind, id string, send func(*pageFrame) error) error {
	key := authorizationKey{account, kind, id}
	hub := &s.state.pageEvents
	hub.mu.Lock()
	a := hub.attempts[key]
	if a == nil {
		worker, cancel := context.WithCancel(context.WithoutCancel(ctx))
		a = &authorizationAttempt{cancel: cancel, changed: make(chan struct{})}
		if hub.attempts == nil {
			hub.attempts = make(map[authorizationKey]*authorizationAttempt)
		}
		hub.attempts[key] = a
		go s.runAuthorization(worker, key, a)
	}
	a.readers++
	hub.mu.Unlock()
	defer func() {
		hub.mu.Lock()
		defer hub.mu.Unlock()
		a.readers--
		if a.readers == 0 {
			delete(hub.attempts, key)
			a.cancel()
		}
	}()
	for {
		a.mu.Lock()
		changed, login, status, done, err := a.changed, a.login, a.wechat, a.done, a.err
		a.mu.Unlock()
		if err != nil {
			return err
		}
		if login != nil {
			return send(&pageFrame{Update: &v1.WatchPageEventsResponse_Login{Login: login}})
		}
		if status != "" {
			if err := send(&pageFrame{Update: &v1.WatchPageEventsResponse_Wechat{Wechat: &v1.CheckWeChatResponse{Status: status}}}); err != nil {
				return err
			}
		}
		if done {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-changed:
		}
	}
}

func (s *endpoints) runAuthorization(ctx context.Context, key authorizationKey, a *authorizationAttempt) {
	if key.kind == "login" {
		value, err := s.Relay.AwaitCodexLogin(ctx, key.account, key.id)
		a.mu.Lock()
		defer a.mu.Unlock()
		if err != nil {
			a.err = s.RPCError(ctx, err)
		} else {
			response, _ := modelsapi.CodexLoginResponse(value, nil)
			a.login = response.Msg
		}
		close(a.changed)
		return
	}
	for {
		status, err := s.Channels.CheckWeChat(ctx, key.account, key.id, "")
		done := err != nil || status == "confirmed" || status == "expired" || status == "need_verifycode"
		a.mu.Lock()
		if a.wechat != status || done {
			a.wechat, a.done, a.err = status, done, s.RPCError(ctx, err)
			close(a.changed)
			a.changed = make(chan struct{})
		}
		a.mu.Unlock()
		if done {
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(1200 * time.Millisecond):
		}
	}
}
