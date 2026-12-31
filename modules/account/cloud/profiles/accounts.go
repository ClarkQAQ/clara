package profiles

import (
	"context"
	"slices"
	"strings"

	ent "clara/ent/cloud"
	"clara/ent/cloud/account"
	"clara/ent/cloud/apikey"
	"clara/ent/cloud/session"
	cachepolicy "clara/internal/cache"
	"clara/internal/store/entutil"
	"clara/pkg/util/cache"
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
	Admin       bool
	Disabled    bool
	CreatedAt   int64
}

func (p AccountProfile) Label() string {
	return AccountLabel(p.ID, p.DisplayName, p.Email, p.NostrPubkey)
}

func EffectiveDisplayName(row *ent.Account) string {
	return profileFromAccount(row).EffectiveDisplayName()
}

func (p AccountProfile) EffectiveDisplayName() string {
	if name := strings.TrimSpace(p.DisplayName); name != "" {
		return name
	}
	if i := strings.LastIndexByte(p.Email, '@'); i > 0 {
		return p.Email[:i]
	}
	const shortNameLength = 8
	if p.NostrPubkey != "" {
		return p.NostrPubkey[:min(len(p.NostrPubkey), shortNameLength)]
	}
	return p.ID[max(0, len(p.ID)-shortNameLength):]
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
	NostrPubkey string
}

type Cache struct {
	client   *ent.Client
	profiles *cache.Cache[string, AccountProfile]
	sessions *cache.Cache[string, SessionIdentity]
	apiKeys  *cache.Cache[string, string]
}

func New(client *ent.Client) *Cache {
	s := &Cache{client: client,
		profiles: cache.New[string, AccountProfile](cachepolicy.Account),
		sessions: cache.New[string, SessionIdentity](cachepolicy.Session),
		apiKeys:  cache.New[string, string](cachepolicy.APIKey),
	}
	s.client.Account.Use(s.accountMutation)
	s.client.Session.Use(credentialMutation(s.sessions, SessionIdentityChanged))
	s.client.APIKey.Use(credentialMutation(s.apiKeys, nil))
	return s
}

func (c *Cache) Close() {
	c.profiles.Close()
	c.sessions.Close()
	c.apiKeys.Close()
}

func profileFromAccount(row *ent.Account) AccountProfile {
	return AccountProfile{
		ID: row.ID, Email: row.Email, NostrPubkey: row.NostrPubkey, DisplayName: row.DisplayName, DetailsLive: row.DetailsLive,
		Admin: row.Admin, SpeechVoice: row.SpeechVoice, Disabled: row.Disabled, CreatedAt: row.CreatedAt,
	}
}

func (s *Cache) AccountProfile(ctx context.Context, id string) (AccountProfile, error) {
	return s.profiles.Get(ctx, id, func(ctx context.Context, id string) (AccountProfile, error) {
		row, err := s.client.Account.Query().Where(account.IDEQ(id)).Select(
			account.FieldID, account.FieldEmail, account.FieldNostrPubkey, account.FieldDisplayName, account.FieldDetailsLive,
			account.FieldSpeechVoice, account.FieldAdmin, account.FieldDisabled, account.FieldCreatedAt,
		).Only(ctx)
		if err != nil {
			return AccountProfile{}, err
		}
		return profileFromAccount(row), nil
	})
}

func (s *Cache) SessionIdentity(ctx context.Context, digest string) (SessionIdentity, error) {
	return s.sessions.Get(ctx, digest, func(ctx context.Context, digest string) (SessionIdentity, error) {
		row, err := s.client.Session.Query().Where(session.IDEQ(digest), session.DesktopEQ(false), session.HasAccountWith(account.DisabledEQ(false))).Select(
			session.FieldAccountID, session.FieldOriginID, session.FieldNostrPubkey,
		).Only(ctx)
		if err != nil {
			return SessionIdentity{}, err
		}
		return SessionIdentity{
			AccountID: row.AccountID, OriginID: row.OriginID, NostrPubkey: row.NostrPubkey,
		}, nil
	})
}

func (s *Cache) APIKeyAccount(ctx context.Context, digest string) (string, error) {
	return s.apiKeys.Get(ctx, digest, func(ctx context.Context, digest string) (string, error) {
		value, err := s.client.APIKey.Query().Where(apikey.IDEQ(digest), apikey.HasAccountWith(account.DisabledEQ(false))).
			Select(apikey.FieldAccountID).Only(ctx)
		if err != nil {
			return "", err
		}
		return value.AccountID, nil
	})
}

type cachedMutation interface {
	ent.Mutation
	ID() (string, bool)
	Tx() (*ent.Tx, error)
}

func (c *Cache) accountMutation(next ent.Mutator) ent.Mutator {
	return ent.MutateFunc(func(ctx context.Context, mutation ent.Mutation) (ent.Value, error) {
		value, err := next.Mutate(ctx, mutation)
		if err != nil || !entutil.AffectedRows(value) {
			return value, err
		}
		accountMutation := mutation.(*ent.AccountMutation)
		deleteAccount := mutation.Op().Is(ent.OpDeleteOne | ent.OpDelete)
		if deleteAccount || mutation.Op().Is(ent.OpCreate) || slices.ContainsFunc(mutation.Fields(), isAccountProfileField) ||
			slices.ContainsFunc(mutation.ClearedFields(), isAccountProfileField) {
			invalidateMutationAfterCommit(c.profiles, accountMutation)
		}
		if deleteAccount {
			entutil.AfterCommit(accountMutation, func() {
				c.sessions.InvalidateAll()
				c.apiKeys.InvalidateAll()
			})
		}
		return value, nil
	})
}

func isAccountProfileField(field string) bool {
	switch field {
	case account.FieldEmail, account.FieldNostrPubkey, account.FieldDisplayName, account.FieldDetailsLive, account.FieldSpeechVoice, account.FieldAdmin, account.FieldDisabled, account.FieldCreatedAt:
		return true
	}
	return false
}

func SessionIdentityChanged(mutation ent.Mutation) bool {
	return !mutation.Op().Is(ent.OpUpdate|ent.OpUpdateOne) || slices.ContainsFunc(mutation.Fields(), func(field string) bool {
		return field != session.FieldSecurityVerifiedAt && field != session.FieldAuthenticatorID
	})
}

func credentialMutation[V any](entries *cache.Cache[string, V], changed func(ent.Mutation) bool) ent.Hook {
	return func(next ent.Mutator) ent.Mutator {
		return ent.MutateFunc(func(ctx context.Context, mutation ent.Mutation) (ent.Value, error) {
			value, err := next.Mutate(ctx, mutation)
			if err != nil || !entutil.AffectedRows(value) {
				return value, err
			}
			if changed == nil || changed(mutation) {
				invalidateMutationAfterCommit(entries, mutation.(cachedMutation))
			}
			return value, nil
		})
	}
}

func invalidateMutationAfterCommit[V any](entries *cache.Cache[string, V], mutation cachedMutation) {
	if id, exists := mutation.ID(); exists {
		entutil.AfterCommit(mutation, func() { entries.Invalidate(id) })
		return
	}
	entutil.AfterCommit(mutation, entries.InvalidateAll)
}
