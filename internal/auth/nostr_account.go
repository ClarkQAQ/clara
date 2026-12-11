package auth

import (
	"context"
	"time"

	"clara/internal/apperror"
	"clara/internal/audit"
	"clara/internal/db/ent"
	"clara/internal/db/ent/account"
	"clara/internal/db/ent/nostrauthevent"
	"clara/internal/db/ent/nostrchallenge"
	"clara/internal/db/ent/session"
	"clara/internal/weborigin"
)

const (
	NostrLink         = "link"
	NostrReauth       = "reauth"
	nostrChallengeTTL = 5 * time.Minute
)

var (
	ErrNostrReplay        = apperror.New("nostr_event_replayed", "This Nostr authentication event has already been used")
	ErrNostrChallenge     = apperror.New("nostr_challenge_invalid", "The Nostr verification challenge is invalid or expired")
	ErrNostrInUse         = apperror.New("nostr_pubkey_in_use", "This Nostr public key is linked to another account")
	ErrNostrAlreadyLinked = apperror.New("nostr_already_linked", "The account is already linked to a different Nostr public key")
)

func (s Service) LoginNostr(ctx context.Context, pubkey, eventID string, expiresAt int64, timezone string, clients ...SessionClient) (*ent.Account, SignInResult, error) {
	if err := s.CheckNostrAdmission(ctx, pubkey); err != nil {
		return nil, SignInResult{}, err
	}
	var value *ent.Account
	var result SignInResult
	err := s.writeAccountCreation(ctx, func(tx *ent.Tx) (string, error) {
		if err := recordNostrEvent(ctx, tx, eventID, expiresAt); err != nil {
			return "", err
		}
		current, err := tx.Account.Query().Where(account.NostrPubkeyEQ(pubkey)).Only(ctx)
		createdID := ""
		switch {
		case ent.IsNotFound(err):
			if !s.RegistrationEnabled() {
				return "", ErrRegistration
			}
			current, err = s.createAccountInTx(ctx, tx, browserTimezone(timezone), accountCredentials{nostrPubkey: pubkey})
			if err != nil {
				return "", err
			}
			createdID = current.ID
		case err != nil:
			return "", err
		default:
			current, err = s.DB.LockAccount(ctx, tx, current.ID)
			if ent.IsNotFound(err) || (err == nil && current.Disabled) {
				return "", ErrCredentials
			}
			if err != nil {
				return "", err
			}
		}
		value = current
		result, err = s.signIn(ctx, tx, current.ID, firstSessionClient(clients), nostrFactor, pubkey)
		return createdID, err
	})
	if err != nil {
		return nil, SignInResult{}, err
	}
	return value.Unwrap(), result, nil
}

func recordNostrEvent(ctx context.Context, tx *ent.Tx, eventID string, expiresAt int64) error {
	if expiresAt <= time.Now().UnixMilli() {
		return ErrCredentials
	}
	used, err := tx.NostrAuthEvent.Query().Where(nostrauthevent.IDEQ(eventID)).Exist(ctx)
	if err != nil {
		return err
	}
	if used {
		return ErrNostrReplay
	}
	return tx.NostrAuthEvent.Create().SetID(eventID).SetExpiresAt(expiresAt).Exec(ctx)
}

func (s Service) BeginNostrAction(ctx context.Context, authorization, origin, action string) (string, error) {
	if !s.NostrEnabled() {
		return "", ErrNostrDisabled
	}
	if (action != NostrLink && action != NostrReauth) || weborigin.Parse(origin) == nil {
		return "", ErrNostrChallenge
	}
	source := sessionDigest(authorization)
	if err := s.checkSessionAdmission(ctx, source); err != nil {
		return "", err
	}
	challenge, err := randomToken()
	if err != nil {
		return "", err
	}
	err = s.write(ctx, func(tx *ent.Tx) error {
		value, login, err := directSecuritySession(ctx, tx.Client(), source, action == NostrLink)
		if err != nil {
			return err
		}
		if action == NostrReauth && value.NostrPubkey == "" {
			return ErrCredentials
		}
		expiresAt := min(time.Now().Add(nostrChallengeTTL).UnixMilli(), login.ExpiresAt)
		return tx.NostrChallenge.Create().SetID(digest(challenge)).SetSessionID(source).
			SetOrigin(origin).SetAction(action).SetExpiresAt(expiresAt).Exec(ctx)
	})
	if err != nil {
		return "", err
	}
	return challenge, nil
}

func (s Service) FinishNostrAction(ctx context.Context, challenge, origin, action, pubkey, eventID string, expiresAt int64) error {
	if !s.NostrEnabled() {
		return ErrNostrDisabled
	}
	if len(challenge) != 64 || (action != NostrLink && action != NostrReauth) {
		return ErrNostrChallenge
	}
	key := digest(challenge)
	attempt, err := findNostrChallenge(ctx, s.DB.Client, key, origin, action)
	if err != nil {
		return err
	}
	if err := s.checkSessionAdmission(ctx, attempt.SessionID); err != nil {
		return err
	}
	if err := s.CheckNostrAdmission(ctx, pubkey); err != nil {
		return err
	}
	return s.write(ctx, func(tx *ent.Tx) error {
		attempt, err := findNostrChallenge(ctx, tx.Client(), key, origin, action)
		if err != nil {
			return err
		}
		value, login, err := directSecuritySession(ctx, tx.Client(), attempt.SessionID, action == NostrLink)
		if err != nil {
			return err
		}
		if err := recordNostrEvent(ctx, tx, eventID, expiresAt); err != nil {
			return err
		}
		if err := tx.NostrChallenge.DeleteOneID(attempt.ID).Exec(ctx); err != nil {
			return err
		}
		if action == NostrReauth {
			if value.NostrPubkey != pubkey {
				return ErrCredentials
			}
			return markSecurityVerified(ctx, tx, login.ID)
		}
		return linkNostr(audit.WithSessionClient(ctx, audit.ClientForSession(login)), tx, value, pubkey)
	})
}

func findNostrChallenge(ctx context.Context, db *ent.Client, id, origin, action string) (*ent.NostrChallenge, error) {
	value, err := db.NostrChallenge.Query().Where(nostrchallenge.IDEQ(id), nostrchallenge.OriginEQ(origin),
		nostrchallenge.ActionEQ(action), nostrchallenge.ExpiresAtGT(time.Now().UnixMilli())).Only(ctx)
	if ent.IsNotFound(err) {
		return nil, ErrNostrChallenge
	}
	return value, err
}

func linkNostr(ctx context.Context, tx *ent.Tx, value *ent.Account, pubkey string) error {
	if value.NostrPubkey == pubkey {
		return nil
	}
	if value.NostrPubkey != "" {
		return ErrNostrAlreadyLinked
	}
	inUse, err := tx.Account.Query().Where(account.NostrPubkeyEQ(pubkey)).Exist(ctx)
	if err != nil {
		return err
	}
	if inUse {
		return ErrNostrInUse
	}
	if err := tx.Account.UpdateOne(value).SetNostrPubkey(pubkey).Exec(ctx); err != nil {
		return err
	}
	return audit.Record(ctx, tx, audit.Actor{Identity: value.ID}, "account.nostr.link", value.ID, nil,
		map[string]string{"nostr_pubkey": pubkey}, nil)
}

func (s Service) RemoveNostr(ctx context.Context, authorization, rpID string, issuers []string) error {
	source := sessionDigest(authorization)
	if err := s.checkSessionAdmission(ctx, source); err != nil {
		return err
	}
	return s.write(ctx, func(tx *ent.Tx) error {
		value, login, err := directSecuritySession(ctx, tx.Client(), source, true)
		if err != nil || value.NostrPubkey == "" {
			return err
		}
		updated, err := tx.Account.UpdateOne(value).ClearNostrPubkey().Save(ctx)
		if err != nil {
			return err
		}
		available, err := s.hasLoginMethod(ctx, tx, updated, rpID, issuers)
		if err != nil {
			return err
		}
		if !available {
			return ErrLastLoginMethod
		}
		if _, err := tx.Session.Delete().Where(session.NostrPubkeyEQ(value.NostrPubkey)).Exec(ctx); err != nil {
			return err
		}
		ctx = audit.WithSessionClient(ctx, audit.ClientForSession(login))
		return audit.Record(ctx, tx, audit.Actor{Identity: value.ID}, "account.nostr.unlink", value.ID,
			map[string]string{"nostr_pubkey": value.NostrPubkey}, nil, nil)
	})
}
