package auth

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/mail"
	"strings"
	"time"

	"clara-cloud/ent"
	entaccount "clara-cloud/ent/account"
	"clara-cloud/ent/oidcidentity"
	"clara-cloud/ent/session"
	"clara-cloud/internal/audit"
	"clara-cloud/internal/config"
	"clara-cloud/internal/db/entstore"
	"clara-code/pkg/util/id"
)

type Service struct {
	DB     *entstore.Store
	Config config.Env
}

func (s Service) write(ctx context.Context, apply func(*ent.Tx) error) error {
	return s.DB.Write(ctx, func(tx *ent.Tx) error {
		if err := s.DB.LockInstallation(ctx, tx); err != nil {
			return err
		}
		return apply(tx)
	})
}

func (s Service) Register(ctx context.Context, email, password string) (*ent.Account, error) {
	if !s.Config.Registration {
		return nil, ErrRegistration
	}
	return s.create(ctx, email, password, nil)
}

func (s Service) Create(ctx context.Context, email, password string, actor audit.Actor) (*ent.Account, error) {
	return s.create(ctx, email, password, &actor)
}

func (s Service) create(ctx context.Context, email, password string, actor *audit.Actor) (*ent.Account, error) {
	email, err := normalizeEmail(email)
	if err != nil {
		return nil, err
	}
	hash, err := passwordHash(ctx, password)
	if err != nil {
		return nil, err
	}
	var value *ent.Account
	err = s.write(ctx, func(tx *ent.Tx) error {
		created, err := insertEntAccount(ctx, tx, email, hash)
		if err != nil {
			return err
		}
		value = created
		if actor != nil {
			return audit.Record(ctx, tx, *actor, "account.create", value.ID, nil, entSnapshot(value), nil)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return value.Unwrap(), nil
}

func insertEntAccount(ctx context.Context, tx *ent.Tx, email, hash string) (*ent.Account, error) {
	exists, err := tx.Account.Query().Where(entaccount.EmailEqualFold(email)).Exist(ctx)
	if err != nil {
		return nil, err
	}
	if exists {
		return nil, ErrEmailInUse
	}
	anyAccount, err := tx.Account.Query().Exist(ctx)
	if err != nil {
		return nil, err
	}
	return tx.Account.Create().SetID(id.New("account")).SetEmail(email).SetPasswordHash(hash).
		SetAdmin(!anyAccount).SetCreatedAt(time.Now().UnixMilli()).Save(ctx)
}

func (s Service) Login(ctx context.Context, email, password string) (*ent.Account, error) {
	if len(password) > 1024 || len(email) > 254 {
		return nil, ErrCredentials
	}
	release, err := passwordWork(ctx)
	if err != nil {
		return nil, err
	}
	defer release()
	value, err := s.DB.Account.Query().Where(entaccount.EmailEqualFold(strings.TrimSpace(email))).Only(ctx)
	if ent.IsNotFound(err) {
		_, _ = HashPassword(password)
		return nil, ErrCredentials
	}
	if err != nil {
		return nil, err
	}
	if value.Disabled || !VerifyPassword(value.PasswordHash, password) {
		return nil, ErrCredentials
	}
	return value, nil
}

func (s Service) Issue(ctx context.Context, accountID string) (string, error) {
	token, err := randomToken()
	if err != nil {
		return "", err
	}
	err = s.write(ctx, func(tx *ent.Tx) error {
		value, err := s.DB.LockAccount(ctx, tx, accountID)
		if ent.IsNotFound(err) {
			return ErrCredentials
		}
		if err != nil {
			return err
		}
		if value.Disabled {
			return ErrCredentials
		}
		return tx.Session.Create().SetID(digest(token)).SetAccountID(accountID).
			SetExpiresAt(time.Now().Add(s.Config.SessionTTL).UnixMilli()).Exec(ctx)
	})
	if err != nil {
		return "", err
	}
	return token, nil
}

func (s Service) Authenticate(ctx context.Context, header string) (*ent.Account, error) {
	token, ok := strings.CutPrefix(header, "Bearer ")
	if !ok || len(token) != 64 {
		return nil, ErrCredentials
	}
	value, err := s.DB.Account.Query().Where(entaccount.DisabledEQ(false),
		entaccount.HasSessionsWith(session.IDEQ(digest(token)), session.ExpiresAtGT(time.Now().UnixMilli()))).Only(ctx)
	if ent.IsNotFound(err) {
		return nil, ErrCredentials
	}
	return value, err
}

func (s Service) Revoke(ctx context.Context, header string) error {
	token, ok := strings.CutPrefix(header, "Bearer ")
	if !ok {
		return ErrCredentials
	}
	return s.write(ctx, func(tx *ent.Tx) error {
		_, err := tx.Session.Delete().Where(session.IDEQ(digest(token))).Exec(ctx)
		return err
	})
}

func (s Service) Promote(ctx context.Context, email string) error {
	email, err := normalizeEmail(email)
	if err != nil {
		return err
	}
	return s.write(ctx, func(tx *ent.Tx) error {
		value, err := tx.Account.Query().Where(entaccount.EmailEqualFold(email)).Only(ctx)
		if ent.IsNotFound(err) {
			return ErrAccountMissing
		}
		if err != nil || value.Admin {
			return err
		}
		before := entSnapshot(value)
		value, err = tx.Account.UpdateOneID(value.ID).SetAdmin(true).Save(ctx)
		if err != nil {
			return err
		}
		return audit.Record(ctx, tx, audit.Actor{Identity: "cli"}, "account.promote", value.ID, before, entSnapshot(value), nil)
	})
}

func (s Service) oidcIdentity(ctx context.Context, issuer, subject, email string, verified bool) (string, error) {
	var accountID string
	err := s.write(ctx, func(tx *ent.Tx) error {
		identity, err := tx.OIDCIdentity.Query().Where(oidcidentity.IssuerEQ(issuer), oidcidentity.SubjectEQ(subject)).Only(ctx)
		if err == nil {
			accountID = identity.AccountID
			return nil
		}
		if !ent.IsNotFound(err) || !verified || len(email) > 254 || !strings.Contains(email, "@") {
			return ErrCredentials
		}
		value, err := insertEntAccount(ctx, tx, strings.ToLower(email), "")
		if err == ErrEmailInUse {
			return ErrCredentials
		}
		if err != nil {
			return err
		}
		accountID = value.ID
		return tx.OIDCIdentity.Create().SetIssuer(issuer).SetSubject(subject).SetAccountID(accountID).Exec(ctx)
	})
	if err != nil {
		return "", err
	}
	return accountID, nil
}

func entSnapshot(value *ent.Account) map[string]any {
	return map[string]any{
		"email": value.Email, "display_name": value.DisplayName, "admin": value.Admin,
		"enabled": !value.Disabled, "created_at": value.CreatedAt,
	}
}

var (
	ErrCredentials  = errors.New("invalid email or password")
	ErrRegistration = errors.New("registration is disabled")
	ErrEmailInUse   = errors.New("email already registered")
)

var passwordSlots = make(chan struct{}, 4)

func passwordWork(ctx context.Context) (func(), error) {
	select {
	case passwordSlots <- struct{}{}:
		return func() { <-passwordSlots }, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func normalizeEmail(email string) (string, error) {
	email = strings.ToLower(strings.TrimSpace(email))
	address, err := mail.ParseAddress(email)
	if err != nil || address.Address != email || len(email) > 254 {
		return "", ErrCredentials
	}
	return email, nil
}

func passwordHash(ctx context.Context, password string) (string, error) {
	if len(password) < 10 || len(password) > 1024 {
		return "", ErrCredentials
	}
	release, err := passwordWork(ctx)
	if err != nil {
		return "", err
	}
	defer release()
	return HashPassword(password)
}

func randomToken() (string, error) {
	var raw [32]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(raw[:]), nil
}

func digest(token string) string {
	hash := sha256.Sum256([]byte(token))
	return hex.EncodeToString(hash[:])
}

var ErrAccountMissing = errors.New("registered account not found")
