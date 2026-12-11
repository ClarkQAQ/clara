package entstore

import (
	"context"
	"slices"
	"strings"
	"time"

	"clara/internal/cache"
	"clara/internal/db/ent"
	"clara/internal/db/ent/account"
	"clara/internal/db/ent/apikey"
	"clara/internal/db/ent/session"
	"fiatjaf.com/nostr"
	"fiatjaf.com/nostr/nip19"
)

type AccountProfile struct {
	ID          string
	Email       string
	NostrPubkey string
	DisplayName string
	DetailsLive bool
	SpeechVoice string
	Disabled    bool
	CreatedAt   int64
}

func (p AccountProfile) Label() string {
	return AccountLabel(p.ID, p.DisplayName, p.Email, p.NostrPubkey)
}

func EffectiveDisplayName(displayName, email string) string {
	if name := strings.TrimSpace(displayName); name != "" {
		return name
	}
	if i := strings.LastIndexByte(email, '@'); i > 0 {
		return email[:i]
	}
	return ""
}

func AccountLabel(id, displayName, email, nostrPubkey string) string {
	if displayName != "" {
		return displayName
	}
	if email != "" {
		return email
	}
	if key, err := nostr.PubKeyFromHexCheap(nostrPubkey); err == nil {
		return nip19.EncodeNpub(key)
	}
	return id
}

type SessionIdentity struct {
	AccountID   string
	OriginID    string
	ExpiresAt   int64
	NostrPubkey string
}

type accountCaches struct {
	profiles *cache.Cache[string, AccountProfile]
	sessions *cache.Cache[string, SessionIdentity]
	apiKeys  *cache.Cache[string, string]
}

func (s *Store) initAccountCaches() {
	s.accounts = accountCaches{
		profiles: cache.New[string, AccountProfile](cache.Account),
		sessions: cache.NewWithExpiry[string](cache.Session, func(value SessionIdentity) time.Time {
			return time.UnixMilli(value.ExpiresAt)
		}),
		apiKeys: cache.New[string, string](cache.APIKey),
	}
	s.Account.Use(s.accounts.accountMutation)
	s.Session.Use(credentialMutation(s.accounts.sessions, sessionIdentityChanged))
	s.APIKey.Use(credentialMutation(s.accounts.apiKeys, nil))
}

func (c accountCaches) close() {
	c.profiles.Close()
	c.sessions.Close()
	c.apiKeys.Close()
}

func (s *Store) AccountProfile(ctx context.Context, id string) (AccountProfile, error) {
	return s.accounts.profiles.Get(ctx, id, func(ctx context.Context, id string) (AccountProfile, error) {
		row, err := s.Account.Query().Where(account.IDEQ(id)).Select(
			account.FieldID, account.FieldEmail, account.FieldNostrPubkey, account.FieldDisplayName, account.FieldDetailsLive,
			account.FieldSpeechVoice, account.FieldDisabled, account.FieldCreatedAt,
		).Only(ctx)
		if err != nil {
			return AccountProfile{}, err
		}
		return AccountProfile{
			ID: row.ID, Email: row.Email, NostrPubkey: row.NostrPubkey, DisplayName: row.DisplayName, DetailsLive: row.DetailsLive,
			SpeechVoice: row.SpeechVoice, Disabled: row.Disabled, CreatedAt: row.CreatedAt,
		}, nil
	})
}

func (s *Store) SessionIdentity(ctx context.Context, digest string) (SessionIdentity, error) {
	return s.accounts.sessions.Get(ctx, digest, func(ctx context.Context, digest string) (SessionIdentity, error) {
		row, err := s.Session.Query().Where(session.IDEQ(digest), session.ExpiresAtGT(time.Now().UnixMilli()),
			session.HasAccountWith(account.DisabledEQ(false))).Select(
			session.FieldAccountID, session.FieldOriginID, session.FieldExpiresAt, session.FieldNostrPubkey,
		).Only(ctx)
		if err != nil {
			return SessionIdentity{}, err
		}
		return SessionIdentity{
			AccountID: row.AccountID, OriginID: row.OriginID, ExpiresAt: row.ExpiresAt, NostrPubkey: row.NostrPubkey,
		}, nil
	})
}

func (s *Store) APIKeyAccount(ctx context.Context, digest string) (string, error) {
	return s.accounts.apiKeys.Get(ctx, digest, func(ctx context.Context, digest string) (string, error) {
		value, err := s.APIKey.Query().Where(apikey.IDEQ(digest), apikey.HasAccountWith(account.DisabledEQ(false))).
			Select(apikey.FieldAccountID).Only(ctx)
		if err != nil {
			return "", err
		}
		return value.AccountID, nil
	})
}

type expiredSessionPrune struct{}

func PruneExpiredSessions(ctx context.Context, tx *ent.Tx, cutoff time.Time) error {
	// Session entries already expire at the row's deadline.
	if cutoff.UnixMilli() <= time.Now().UnixMilli() {
		ctx = context.WithValue(ctx, expiredSessionPrune{}, true)
	}
	_, err := tx.Session.Delete().Where(session.ExpiresAtLTE(cutoff.UnixMilli())).Exec(ctx)
	return err
}

type cachedMutation interface {
	ent.Mutation
	ID() (string, bool)
	Tx() (*ent.Tx, error)
}

func (c accountCaches) accountMutation(next ent.Mutator) ent.Mutator {
	return ent.MutateFunc(func(ctx context.Context, mutation ent.Mutation) (ent.Value, error) {
		value, err := next.Mutate(ctx, mutation)
		if err != nil || !mutationAffectedRows(value) {
			return value, err
		}
		accountMutation := mutation.(*ent.AccountMutation)
		deleteAccount := mutation.Op().Is(ent.OpDeleteOne | ent.OpDelete)
		if deleteAccount || mutation.Op().Is(ent.OpCreate) || slices.ContainsFunc(mutation.Fields(), isAccountProfileField) ||
			slices.ContainsFunc(mutation.ClearedFields(), isAccountProfileField) {
			invalidateMutationAfterCommit(c.profiles, accountMutation)
		}
		if deleteAccount {
			invalidateAfterCommit(accountMutation, func() {
				c.sessions.InvalidateAll()
				c.apiKeys.InvalidateAll()
			})
		}
		return value, nil
	})
}

func isAccountProfileField(field string) bool {
	switch field {
	case account.FieldEmail, account.FieldNostrPubkey, account.FieldDisplayName, account.FieldDetailsLive, account.FieldSpeechVoice, account.FieldDisabled, account.FieldCreatedAt:
		return true
	}
	return false
}

func sessionIdentityChanged(ctx context.Context, mutation ent.Mutation) bool {
	if mutation.Op().Is(ent.OpDelete) && ctx.Value(expiredSessionPrune{}) != nil {
		return false
	}
	return !mutation.Op().Is(ent.OpUpdate|ent.OpUpdateOne) || slices.ContainsFunc(mutation.Fields(), func(field string) bool {
		return field != session.FieldSecurityVerifiedAt && field != session.FieldAuthenticatorID
	})
}

func credentialMutation[V any](entries *cache.Cache[string, V], changed func(context.Context, ent.Mutation) bool) ent.Hook {
	return func(next ent.Mutator) ent.Mutator {
		return ent.MutateFunc(func(ctx context.Context, mutation ent.Mutation) (ent.Value, error) {
			value, err := next.Mutate(ctx, mutation)
			if err != nil || !mutationAffectedRows(value) {
				return value, err
			}
			if changed == nil || changed(ctx, mutation) {
				invalidateMutationAfterCommit(entries, mutation.(cachedMutation))
			}
			return value, nil
		})
	}
}

func mutationAffectedRows(value ent.Value) bool {
	count, bulk := value.(int)
	return !bulk || count > 0
}

func invalidateMutationAfterCommit[V any](entries *cache.Cache[string, V], mutation cachedMutation) {
	if id, exists := mutation.ID(); exists {
		invalidateAfterCommit(mutation, func() { entries.Invalidate(id) })
		return
	}
	invalidateAfterCommit(mutation, entries.InvalidateAll)
}

func invalidateAfterCommit(mutation cachedMutation, invalidate func()) {
	tx, err := mutation.Tx()
	if err != nil {
		invalidate()
		return
	}
	tx.OnCommit(func(next ent.Committer) ent.Committer {
		return ent.CommitFunc(func(ctx context.Context, tx *ent.Tx) error {
			if err := next.Commit(ctx, tx); err != nil {
				return err
			}
			invalidate()
			return nil
		})
	})
}
