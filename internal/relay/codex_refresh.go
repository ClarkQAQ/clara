package relay

import (
	"context"
	"errors"
	"net/url"
	"slices"
	"time"

	ent "clara/ent/cloud"
)

// CodexAuthorization is stored with the channel's encrypted credentials and
// exported only through the administrative routing backup.
type CodexAuthorization struct {
	AccountID      string `json:"account_id"`
	Access         string `json:"access_token"`
	Refresh        string `json:"refresh_token"`
	ExpiresAt      int64  `json:"expires_at"`
	ReauthRequired bool   `json:"reauth_required,omitempty"`
}

func (a CodexAuthorization) valid() bool {
	return a.AccountID != "" && a.Access != "" && a.Refresh != "" && a.ExpiresAt > 0
}

func (k *Key) setCodex(a CodexAuthorization) {
	k.AccountID, k.ExpiresAt, k.ReauthRequired = a.AccountID, a.ExpiresAt, a.ReauthRequired
	k.HasSecret = true
	k.authorization, k.OAuthDraft = nil, ""
}

type codexRefreshKey struct {
	channel, key string
	grant        CodexAuthorization
}

type codexRefresh struct {
	done    chan struct{}
	cancel  context.CancelFunc
	waiters int
	grant   CodexAuthorization
	err     error
}

func (s *Service) resolveCodex(ctx context.Context, candidate Candidate, rejectedAccess string) (CodexAuthorization, error) {
	channel, err := s.cachedChannel(ctx, candidate.ChannelID)
	if err != nil {
		return CodexAuthorization{}, err
	}
	config := channel.config
	if config.Kind != ChannelKindCodex || !config.Enabled || !slices.Contains(config.Models, candidate.Model) ||
		!slices.Contains(enabledKeys(config, candidate.KeyID), candidate.KeyID) {
		return CodexAuthorization{}, ErrUpstreamUnavailable
	}
	values, err := s.decryptChannelCredentials(candidate.ChannelID, channel.ciphertext)
	if err != nil {
		return CodexAuthorization{}, err
	}
	grant := values.Codex[candidate.KeyID]
	if !grant.valid() || grant.ReauthRequired {
		return CodexAuthorization{}, ErrCodexReauthRequired
	}
	if grant.ExpiresAt > time.Now().UnixMilli() && rejectedAccess != grant.Access {
		return grant, nil
	}

	if err := ctx.Err(); err != nil {
		return CodexAuthorization{}, err
	}
	// Rotation belongs to the authorization, not the first model request.
	key := codexRefreshKey{candidate.ChannelID, candidate.KeyID, grant}
	s.codex.mu.Lock()
	if s.codex.refreshes == nil {
		s.codex.refreshes = make(map[codexRefreshKey]*codexRefresh)
	}
	call := s.codex.refreshes[key]
	if call == nil {
		refreshCtx, cancel := context.WithCancel(context.WithoutCancel(ctx))
		call = &codexRefresh{done: make(chan struct{}), cancel: cancel}
		s.codex.refreshes[key] = call
		go func() {
			defer cancel()
			call.grant, call.err = s.refreshCodex(refreshCtx, candidate, grant)
			s.codex.mu.Lock()
			delete(s.codex.refreshes, key)
			close(call.done)
			s.codex.mu.Unlock()
		}()
	}
	call.waiters++
	s.codex.mu.Unlock()
	select {
	case <-ctx.Done():
		s.codex.mu.Lock()
		call.waiters--
		if call.waiters == 0 {
			call.cancel()
		}
		s.codex.mu.Unlock()
		return CodexAuthorization{}, ctx.Err()
	case <-call.done:
		return call.grant, call.err
	}
}

func (s *Service) refreshCodex(ctx context.Context, candidate Candidate, old CodexAuthorization) (CodexAuthorization, error) {
	// A completed refresh may have left the in-flight map after our cache read.
	channel, secrets, err := s.channel(ctx, s.DB.Client, candidate.ChannelID)
	if err != nil {
		return CodexAuthorization{}, err
	}
	current := secrets.Codex[candidate.KeyID]
	if channel.Kind != ChannelKindCodex || !channel.Enabled || current.AccountID != old.AccountID ||
		!slices.Contains(enabledKeys(channel, candidate.KeyID), candidate.KeyID) {
		return CodexAuthorization{}, ErrUpstreamUnavailable
	}
	if current != old {
		if current.valid() && !current.ReauthRequired && current.ExpiresAt > time.Now().UnixMilli() {
			return current, nil
		}
		return CodexAuthorization{}, ErrUpstreamUnavailable
	}

	next, err := s.codexToken(ctx, channel.Limits, url.Values{"grant_type": {"refresh_token"}, "refresh_token": {old.Refresh}})
	if err != nil && !errors.Is(err, ErrCodexReauthRequired) {
		return CodexAuthorization{}, err
	}
	if err != nil || next.AccountID != old.AccountID {
		next = old
		next.ReauthRequired = true
	}
	// Once the provider has rotated the token, persist it even if the caller disconnected.
	ctx = context.WithoutCancel(ctx)
	err = s.writeRouting(ctx, &routingChange{channel: candidate.ChannelID}, func(tx *ent.Tx) error {
		value, saved, err := s.channel(ctx, tx.Client(), candidate.ChannelID)
		if err != nil {
			return err
		}
		if value.Kind != ChannelKindCodex || saved.Codex[candidate.KeyID] != old {
			return ErrUpstreamUnavailable
		}
		for i := range value.Keys {
			if value.Keys[i].ID == candidate.KeyID {
				value.Keys[i].setCodex(next)
				saved.Codex[candidate.KeyID] = next
				channel = value
				return s.saveChannel(ctx, tx, value, saved, true)
			}
		}
		return ErrUpstreamUnavailable
	})
	if err != nil {
		return CodexAuthorization{}, err
	}
	if next.ReauthRequired {
		return CodexAuthorization{}, ErrCodexReauthRequired
	}
	if !channel.Enabled || !slices.Contains(enabledKeys(channel, candidate.KeyID), candidate.KeyID) {
		return CodexAuthorization{}, ErrUpstreamUnavailable
	}
	return next, nil
}
