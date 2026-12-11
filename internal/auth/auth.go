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

	"clara/internal/accounttimezone"
	"clara/internal/apperror"
	"clara/internal/audit"
	"clara/internal/authzen"
	"clara/internal/billing"
	"clara/internal/blob"
	"clara/internal/config"
	"clara/internal/db/ent"
	entaccount "clara/internal/db/ent/account"
	"clara/internal/db/entstore"
	"clara/internal/id"
	"clara/internal/runtimesettings"
)

type Service struct {
	DB       *entstore.Store
	Blobs    *blob.Store
	Config   config.Env
	Settings *runtimesettings.Store
	AuthZEN  *authzen.Client
}

func (s Service) write(ctx context.Context, apply func(*ent.Tx) error) error {
	return s.DB.Write(ctx, func(tx *ent.Tx) error {
		if err := s.DB.LockInstallation(ctx, tx); err != nil {
			return err
		}
		return apply(tx)
	})
}

func (s Service) writeAccountCreation(ctx context.Context, create func(*ent.Tx) (string, error)) error {
	if s.Blobs != nil {
		return s.Blobs.WriteAccountWithDefaults(ctx, create)
	}
	return s.write(ctx, func(tx *ent.Tx) error {
		_, err := create(tx)
		return err
	})
}

func (s Service) accountSettings() runtimesettings.Account {
	if s.Settings != nil {
		return s.Settings.Account()
	}
	return runtimesettings.Account{Registration: s.Config.Registration, SessionTTL: s.Config.SessionTTL}
}

func (s Service) RegistrationEnabled() bool {
	return s.accountSettings().Registration
}

func (s Service) Register(ctx context.Context, email, password string) (*ent.Account, error) {
	return s.RegisterWithTimezone(ctx, email, password, "")
}

func (s Service) RegisterWithTimezone(ctx context.Context, email, password, timezone string) (*ent.Account, error) {
	if !s.RegistrationEnabled() {
		return nil, ErrRegistration
	}
	return s.create(ctx, email, password, browserTimezone(timezone), nil)
}

func (s Service) Create(ctx context.Context, email, password string, actor audit.Actor) (*ent.Account, error) {
	return s.create(ctx, email, password, "", &actor)
}

func (s Service) create(ctx context.Context, email, password, timezone string, actor *audit.Actor) (*ent.Account, error) {
	email, err := normalizeEmail(email)
	if err != nil {
		return nil, err
	}
	hash, err := passwordHash(ctx, password)
	if err != nil {
		return nil, err
	}
	var value *ent.Account
	err = s.writeAccountCreation(ctx, func(tx *ent.Tx) (string, error) {
		if actor == nil && !s.RegistrationEnabled() {
			return "", ErrRegistration
		}
		created, err := s.createAccountInTx(ctx, tx, timezone, accountCredentials{email: email, passwordHash: hash})
		if err != nil {
			return "", err
		}
		value = created
		if actor != nil {
			err = audit.Record(ctx, tx, *actor, "account.create", value.ID, nil, entSnapshot(value), nil)
		}
		return value.ID, err
	})
	if err != nil {
		return nil, err
	}
	return value.Unwrap(), nil
}

func browserTimezone(value string) string {
	if _, err := accounttimezone.Load(value); err != nil {
		return ""
	}
	return value
}

type accountCredentials struct {
	email, passwordHash, nostrPubkey string
}

func (s Service) createAccountInTx(ctx context.Context, tx *ent.Tx, timezone string, credentials accountCredentials) (*ent.Account, error) {
	if credentials.email != "" {
		exists, err := tx.Account.Query().Where(entaccount.EmailEqualFold(credentials.email)).Exist(ctx)
		if err != nil {
			return nil, err
		}
		if exists {
			return nil, ErrEmailInUse
		}
	}
	anyAccount, err := tx.Account.Query().Exist(ctx)
	if err != nil {
		return nil, err
	}
	var settings billing.Settings
	if s.Settings != nil {
		values, err := s.Settings.ReadInTx(ctx, tx, true)
		if err != nil {
			return nil, err
		}
		settings = values.Billing
	}
	create := tx.Account.Create().SetID(id.New("account")).SetPasswordHash(credentials.passwordHash).
		SetAdmin(!anyAccount).SetCreatedAt(time.Now().UnixMilli())
	if credentials.email != "" {
		create.SetEmail(credentials.email)
	}
	if credentials.nostrPubkey != "" {
		create.SetNostrPubkey(credentials.nostrPubkey)
	}
	created, err := create.Save(ctx)
	if err != nil {
		return nil, err
	}
	if timezone != "" {
		if err := tx.AccountPreference.Create().SetAccountID(created.ID).SetCalendarTimezone(timezone).Exec(ctx); err != nil {
			return nil, err
		}
	}
	if err := billing.AssignDefault(ctx, tx, settings, created.ID, created.CreatedAt); err != nil {
		return nil, err
	}
	if _, err := s.createAPIKey(ctx, tx, created.ID); err != nil {
		return nil, err
	}
	return created, nil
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

func (s Service) Issue(ctx context.Context, accountID string, clients ...SessionClient) (string, error) {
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
		enabled, err := authenticatorEnabled(ctx, tx.Client(), accountID)
		if err != nil {
			return err
		}
		if enabled {
			return ErrMFAReauthRequired
		}
		return s.issueSession(ctx, tx, accountID, token, firstSessionClient(clients), false, "")
	})
	if err != nil {
		return "", err
	}
	return token, nil
}

func (s Service) IssuePasswordSession(ctx context.Context, verified *ent.Account, clients ...SessionClient) (SignInResult, error) {
	var result SignInResult
	err := s.write(ctx, func(tx *ent.Tx) error {
		current, err := s.DB.LockAccount(ctx, tx, verified.ID)
		if ent.IsNotFound(err) {
			return ErrCredentials
		}
		if err != nil {
			return err
		}
		if current.Disabled || current.PasswordHash != verified.PasswordHash || current.Email != verified.Email {
			return ErrCredentials
		}
		result, err = s.signIn(ctx, tx, current.ID, firstSessionClient(clients), passwordFactor, passwordProof(current))
		return err
	})
	if err != nil {
		return SignInResult{}, err
	}
	return result, nil
}

func (s Service) Authenticate(ctx context.Context, header string) (*ent.Account, error) {
	id := sessionDigest(header)
	if id == "" {
		return nil, ErrCredentials
	}
	value, login, err := findSecuritySession(ctx, s.DB.Client, id)
	if err != nil {
		return nil, err
	}
	if err := s.checkAdmissionSource(ctx, login.NostrPubkey, login.AccountID, login.OriginID); err != nil {
		return nil, err
	}
	return value, nil
}

func (s Service) AuthenticateSession(ctx context.Context, header string) (entstore.AccountProfile, error) {
	_, profile, err := s.sessionProfile(ctx, header)
	return profile, err
}

func (s Service) sessionProfile(ctx context.Context, header string) (entstore.SessionIdentity, entstore.AccountProfile, error) {
	id := sessionDigest(header)
	if id == "" {
		return entstore.SessionIdentity{}, entstore.AccountProfile{}, ErrCredentials
	}
	identity, err := s.DB.SessionIdentity(ctx, id)
	if ent.IsNotFound(err) {
		err = ErrCredentials
	}
	if err != nil {
		return entstore.SessionIdentity{}, entstore.AccountProfile{}, err
	}
	if identity.ExpiresAt <= time.Now().UnixMilli() {
		return entstore.SessionIdentity{}, entstore.AccountProfile{}, ErrCredentials
	}
	profile, err := s.accountProfile(ctx, identity.AccountID)
	if err != nil {
		return entstore.SessionIdentity{}, entstore.AccountProfile{}, err
	}
	if err := s.checkAdmissionSource(ctx, identity.NostrPubkey, identity.AccountID, identity.OriginID); err != nil {
		return entstore.SessionIdentity{}, entstore.AccountProfile{}, err
	}
	if identity.ExpiresAt <= time.Now().UnixMilli() {
		return entstore.SessionIdentity{}, entstore.AccountProfile{}, ErrCredentials
	}
	return identity, profile, nil
}

func (s Service) accountProfile(ctx context.Context, id string) (entstore.AccountProfile, error) {
	profile, err := s.DB.AccountProfile(ctx, id)
	if ent.IsNotFound(err) || (err == nil && profile.Disabled) {
		return entstore.AccountProfile{}, ErrCredentials
	}
	return profile, err
}

func (s Service) Revoke(ctx context.Context, header string) error {
	token, ok := strings.CutPrefix(header, "Bearer ")
	if !ok {
		return ErrCredentials
	}
	return s.write(ctx, func(tx *ent.Tx) error {
		row, err := tx.Session.Get(ctx, digest(token))
		if ent.IsNotFound(err) {
			return nil
		}
		if err != nil {
			return err
		}
		if err := tx.Session.DeleteOneID(row.ID).Exec(ctx); err != nil {
			return err
		}
		if row.ExpiresAt <= time.Now().UnixMilli() {
			return nil
		}
		ctx = audit.WithSessionClient(ctx, audit.ClientForSession(row))
		return audit.Record(ctx, tx, audit.Actor{Origin: row.OriginID, Identity: row.AccountID}, "account.logout", row.AccountID, nil, nil, nil)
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

func entSnapshot(value *ent.Account) map[string]any {
	return map[string]any{
		"email": value.Email, "nostr_pubkey": value.NostrPubkey, "display_name": value.DisplayName, "admin": value.Admin,
		"enabled": !value.Disabled, "created_at": value.CreatedAt,
	}
}

var (
	ErrCredentials  = apperror.New("credentials_invalid", "Invalid email or password")
	ErrRegistration = apperror.New("registration_disabled", "Registration is disabled")
	ErrEmailInUse   = apperror.New("email_in_use", "This email address is already registered")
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
