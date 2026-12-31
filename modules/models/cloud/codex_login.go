package relay

import (
	"cmp"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"clara/internal/apperror"
	"clara/internal/selected/account/cloud"
	"clara/internal/selected/settings/cloud"
	"golang.org/x/oauth2"
)

const (
	ChannelKindCodex = "openai-codex"
	CodexEndpoint    = "https://chatgpt.com/backend-api/codex"
	codexClientID    = "app_EMoamEEZ73f0CkXaXp7hrann"
	codexRedirect    = "http://localhost:1455/auth/callback"
)

var (
	ErrCodexLoginExpired    = apperror.New("codex_login_expired", "Codex login expired. Start a new login.")
	ErrCodexLoginFailed     = apperror.New("codex_login_failed", "Could not complete Codex login")
	ErrCodexLoginDenied     = apperror.New("codex_login_denied", "Codex authorization was declined")
	ErrCodexCallbackInvalid = apperror.New("codex_callback_invalid", "Invalid Codex authorization code or callback URL")
	ErrCodexReauthRequired  = apperror.New("codex_reauth_required", "Sign in to Codex again")
)

type CodexLogin struct {
	DraftID, Status, AccountID                  string
	AuthorizationURL, VerificationURL, UserCode string
	ExpiresAt                                   int64
	Interval                                    int
}

type codexState struct {
	mu                          sync.Mutex
	drafts                      map[string]*codexDraft
	refreshes                   map[codexRefreshKey]*codexRefresh
	authURL, endpoint, redirect string
}

func (s *Service) codexEndpoint() string {
	return cmp.Or(s.codex.endpoint, CodexEndpoint)
}

func (s *Service) codexIssuer() string {
	return cmp.Or(s.codex.authURL, "https://auth.openai.com")
}

type codexDraft struct {
	limits                                               runtimesettings.ChannelLimits
	owner, state, verifier, deviceID, redirect, callback string
	login                                                CodexLogin
	authorization                                        CodexAuthorization
	nextPoll                                             time.Time
	busy, claimed                                        bool
	ctx                                                  context.Context
	cancel                                               context.CancelFunc
	listener                                             *http.Server
	changed                                              chan struct{}
	expiry                                               *time.Timer
}

func (d *codexDraft) notify() {
	close(d.changed)
	d.changed = make(chan struct{})
}

func (s *Service) StartCodexLogin(ctx context.Context, owner, method string) (CodexLogin, error) {
	return s.StartCodexLoginWithLimits(ctx, owner, method, runtimesettings.ChannelLimits{})
}

func (s *Service) StartCodexLoginWithLimits(ctx context.Context, owner, method string, limits runtimesettings.ChannelLimits) (CodexLogin, error) {
	draft := &codexDraft{changed: make(chan struct{}), limits: limits, owner: owner, login: CodexLogin{DraftID: rand.Text(), Status: "pending"}}
	switch method {
	case "browser":
		draft.verifier, draft.state = oauth2.GenerateVerifier(), rand.Text()
		draft.redirect = cmp.Or(s.codex.redirect, codexRedirect)
		draft.login.Interval = 1
		draft.login.ExpiresAt = time.Now().Add(auth.OIDCLoginTTL).UnixMilli()
		draft.login.AuthorizationURL = s.codexIssuer() + "/oauth/authorize?" + url.Values{
			"response_type": {"code"}, "client_id": {codexClientID}, "redirect_uri": {draft.redirect},
			"scope": {"openid profile email offline_access"}, "state": {draft.state},
			"code_challenge": {oauth2.S256ChallengeFromVerifier(draft.verifier)}, "code_challenge_method": {"S256"},
			"id_token_add_organizations": {"true"}, "codex_cli_simplified_flow": {"true"}, "originator": {codexOriginator},
		}.Encode()
	case "device_code":
		var device struct {
			DeviceID  string      `json:"device_auth_id"`
			UserCode  string      `json:"user_code"`
			Interval  json.Number `json:"interval"`
			ExpiresIn json.Number `json:"expires_in"`
		}
		if err := s.codexDeviceRequest(ctx, limits, "usercode", map[string]string{"client_id": codexClientID}, &device); err != nil {
			return CodexLogin{}, err
		}
		if device.DeviceID == "" || device.UserCode == "" {
			return CodexLogin{}, ErrCodexLoginFailed
		}
		interval, _ := device.Interval.Int64()
		lifetime, _ := device.ExpiresIn.Int64()
		// RFC 8628 specifies a five-second polling default. Codex uses a 15-minute device code.
		if interval <= 0 {
			interval = 5
		}
		if lifetime <= 0 {
			lifetime = 15 * 60
		}
		draft.deviceID = device.DeviceID
		draft.login.VerificationURL = s.codexIssuer() + "/codex/device"
		draft.login.UserCode = device.UserCode
		draft.login.Interval = int(interval)
		draft.login.ExpiresAt = time.Now().Add(time.Duration(lifetime) * time.Second).UnixMilli()
	default:
		return CodexLogin{}, ErrRoute
	}
	if err := ctx.Err(); err != nil {
		return CodexLogin{}, err
	}
	draft.ctx, draft.cancel = context.WithCancel(context.Background())
	s.codex.mu.Lock()
	defer s.codex.mu.Unlock()
	if s.codex.drafts == nil {
		s.codex.drafts = make(map[string]*codexDraft)
	}
	s.codex.drafts[draft.login.DraftID] = draft
	if draft.deviceID == "" {
		s.listenCodexCallback(ctx, draft)
	}
	s.expireCodexDraft(draft)
	return draft.login, nil
}

func (s *Service) listenCodexCallback(ctx context.Context, draft *codexDraft) {
	redirect, err := url.Parse(draft.redirect)
	if err != nil {
		return
	}
	listener, err := new(net.ListenConfig).Listen(ctx, "tcp", net.JoinHostPort("127.0.0.1", redirect.Port()))
	if err != nil {
		// Another local client can own the loopback port. The manual callback still works.
		return
	}
	server := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != redirect.Path {
			http.NotFound(w, r)
			return
		}
		query := r.URL.Query()
		if query.Get("state") != draft.state || query.Get("code") == "" && query.Get("error") == "" {
			http.Error(w, "Invalid Codex callback", http.StatusBadRequest)
			return
		}
		s.codex.mu.Lock()
		if draft.callback == "" {
			draft.callback = r.URL.RawQuery
			draft.notify()
		}
		s.codex.mu.Unlock()
		_, _ = io.WriteString(w, "Return to Clara to finish signing in.")
	})}
	draft.listener = server
	go func() { _ = server.Serve(listener) }()
}

func codexCallback(raw, state string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", ErrCodexCallbackInvalid
	}
	if _, query, ok := strings.Cut(raw, "?"); ok {
		raw = query
	} else if !strings.Contains(raw, "=") {
		code, returned, ok := strings.Cut(raw, "#")
		if code == "" || ok && returned != state {
			return "", ErrCodexCallbackInvalid
		}
		return code, nil
	}
	query, err := url.ParseQuery(raw)
	if err != nil || query.Get("state") != state {
		return "", ErrCodexCallbackInvalid
	}
	if query.Get("error") != "" {
		return "", ErrCodexLoginDenied
	}
	if query.Get("code") == "" {
		return "", ErrCodexCallbackInvalid
	}
	return query.Get("code"), nil
}

func (s *Service) FinishCodexLogin(ctx context.Context, owner, draftID, callback string) (CodexLogin, error) {
	s.codex.mu.Lock()
	d := s.codex.drafts[draftID]
	if d == nil || d.owner != owner {
		s.codex.mu.Unlock()
		return CodexLogin{}, ErrCodexLoginExpired
	}
	now := time.Now()
	if d.login.ExpiresAt <= now.UnixMilli() {
		if !d.claimed {
			s.discardCodexDraft(d)
		}
		s.codex.mu.Unlock()
		return CodexLogin{}, ErrCodexLoginExpired
	}
	if d.deviceID == "" && d.login.Status == "pending" {
		d.login.ExpiresAt = now.Add(auth.OIDCLoginTTL).UnixMilli()
		s.expireCodexDraft(d)
	}
	login := d.login
	if d.busy || login.Status == "authorized" || now.Before(d.nextPoll) {
		s.codex.mu.Unlock()
		return login, nil
	}
	callback = cmp.Or(callback, d.callback)
	if d.deviceID == "" && callback == "" {
		s.codex.mu.Unlock()
		return login, nil
	}
	d.busy = true
	s.codex.mu.Unlock()

	ctx, cancel := context.WithCancel(ctx)
	stop := context.AfterFunc(d.ctx, cancel)
	defer cancel()
	defer stop()
	grant, err := s.completeCodexLogin(ctx, d, callback)
	s.codex.mu.Lock()
	defer s.codex.mu.Unlock()
	d.busy = false
	defer d.notify()
	if s.codex.drafts[draftID] != d {
		return CodexLogin{}, ErrCodexLoginExpired
	}
	switch {
	case errors.Is(err, errCodexPending), errors.Is(err, errCodexSlowDown):
		if errors.Is(err, errCodexSlowDown) {
			d.login.Interval += 5
		}
		d.nextPoll = time.Now().Add(time.Duration(d.login.Interval) * time.Second)
		return d.login, nil
	case errors.Is(err, ErrCodexLoginDenied), errors.Is(err, ErrCodexLoginExpired):
		s.discardCodexDraft(d)
		return CodexLogin{}, err
	case err != nil:
		return CodexLogin{}, err
	}
	d.authorization = grant
	d.login = CodexLogin{Status: "authorized", DraftID: draftID, AccountID: grant.AccountID, ExpiresAt: grant.ExpiresAt}
	d.callback = ""
	if d.listener != nil {
		_ = d.listener.Close()
		d.listener = nil
	}
	s.expireCodexDraft(d)
	return d.login, nil
}

func (s *Service) completeCodexLogin(ctx context.Context, d *codexDraft, callback string) (CodexAuthorization, error) {
	var code string
	verifier, redirect := d.verifier, d.redirect
	if d.deviceID == "" {
		var err error
		code, err = codexCallback(callback, d.state)
		if err != nil {
			return CodexAuthorization{}, err
		}
	} else {
		var result struct {
			Code     string `json:"authorization_code"`
			Verifier string `json:"code_verifier"`
		}
		if err := s.codexDeviceRequest(ctx, d.limits, "token", map[string]string{
			"device_auth_id": d.deviceID, "user_code": d.login.UserCode,
		}, &result); err != nil {
			return CodexAuthorization{}, err
		}
		if result.Code == "" || result.Verifier == "" {
			return CodexAuthorization{}, ErrCodexLoginFailed
		}
		code, verifier, redirect = result.Code, result.Verifier, s.codexIssuer()+"/deviceauth/callback"
	}
	return s.codexToken(ctx, d.limits, url.Values{
		"grant_type": {"authorization_code"}, "code": {code}, "code_verifier": {verifier}, "redirect_uri": {redirect},
	})
}

func (s *Service) expireCodexDraft(d *codexDraft) {
	if d.expiry != nil {
		d.expiry.Stop()
	}
	expiry := d.login.ExpiresAt
	d.expiry = time.AfterFunc(time.Until(time.UnixMilli(expiry)), func() {
		s.codex.mu.Lock()
		defer s.codex.mu.Unlock()
		if d.login.ExpiresAt == expiry && !d.claimed {
			s.discardCodexDraft(d)
		}
	})
}

func (s *Service) discardCodexDraft(d *codexDraft) {
	delete(s.codex.drafts, d.login.DraftID)
	d.cancel()
	if d.expiry != nil {
		d.expiry.Stop()
	}
	if d.listener != nil {
		_ = d.listener.Close()
	}
}

func (s *Service) CancelCodexLogin(owner, draftID string) error {
	s.codex.mu.Lock()
	defer s.codex.mu.Unlock()
	if d := s.codex.drafts[draftID]; d != nil && d.owner == owner && !d.claimed {
		s.discardCodexDraft(d)
	}
	return nil
}

func (s *Service) closeCodexAuthorizations() {
	s.codex.mu.Lock()
	defer s.codex.mu.Unlock()
	for _, d := range s.codex.drafts {
		s.discardCodexDraft(d)
	}
	for _, call := range s.codex.refreshes {
		call.cancel()
	}
}

func (s *Service) claimCodexDrafts(owner string, channel *Channel) ([]*codexDraft, error) {
	if channel.Kind != ChannelKindCodex {
		return nil, nil
	}
	s.codex.mu.Lock()
	defer s.codex.mu.Unlock()
	var drafts []*codexDraft
	for i := range channel.Keys {
		key := &channel.Keys[i]
		if key.OAuthDraft == "" {
			continue
		}
		d := s.codex.drafts[key.OAuthDraft]
		if d == nil || d.owner != owner || d.claimed || d.login.Status != "authorized" || d.login.ExpiresAt <= time.Now().UnixMilli() {
			return nil, ErrCodexLoginExpired
		}
		if slices.Contains(drafts, d) {
			return nil, ErrRoute
		}
		key.authorization = &d.authorization
		drafts = append(drafts, d)
	}
	for _, d := range drafts {
		d.claimed = true
	}
	return drafts, nil
}

func (s *Service) releaseCodexDrafts(drafts []*codexDraft, saved bool) {
	if len(drafts) == 0 {
		return
	}
	s.codex.mu.Lock()
	defer s.codex.mu.Unlock()
	for _, d := range drafts {
		d.claimed = false
		if saved || d.login.ExpiresAt <= time.Now().UnixMilli() {
			s.discardCodexDraft(d)
		}
	}
}

// AwaitCodexLogin waits for the local callback or the provider's next device-code check.
func (s *Service) AwaitCodexLogin(ctx context.Context, owner, id string) (CodexLogin, error) {
	for {
		s.codex.mu.Lock()
		d := s.codex.drafts[id]
		if d == nil || d.owner != owner {
			s.codex.mu.Unlock()
			return CodexLogin{}, ErrCodexLoginExpired
		}
		login, done, changed := d.login, d.ctx.Done(), d.changed
		browser, busy, callback := d.deviceID == "", d.busy, d.callback != ""
		next := d.nextPoll
		s.codex.mu.Unlock()
		if login.Status == "authorized" {
			return login, nil
		}
		if busy || !browser || !callback {
			var poll <-chan time.Time
			if !browser && !busy {
				delay := time.Duration(login.Interval) * time.Second
				if !next.IsZero() {
					delay = time.Until(next)
				}
				poll = time.After(delay)
			}
			select {
			case <-ctx.Done():
				return CodexLogin{}, ctx.Err()
			case <-done:
				return CodexLogin{}, ErrCodexLoginExpired
			case <-changed:
				continue
			case <-poll:
			}
		}
		value, err := s.FinishCodexLogin(ctx, owner, id, "")
		if err != nil || value.Status == "authorized" {
			return value, err
		}
	}
}
