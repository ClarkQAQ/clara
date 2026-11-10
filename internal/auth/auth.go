package auth

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"net/mail"
	"strings"
	"time"

	"clara-cloud/internal/audit"
	"clara-cloud/internal/config"
	"clara-cloud/internal/db"
	"clara-cloud/internal/db/query"
	"clara-code/pkg/util/id"
)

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

type Service struct {
	DB     *db.Store
	Config config.Env
}

func (s Service) Register(ctx context.Context, email, password string) (query.Account, error) {
	if !s.Config.Registration {
		return query.Account{}, ErrRegistration
	}
	return s.create(ctx, email, password, nil)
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

func (s Service) Create(ctx context.Context, email, password string, actor audit.Actor) (query.Account, error) {
	return s.create(ctx, email, password, &actor)
}

func (s Service) create(ctx context.Context, email, password string, actor *audit.Actor) (query.Account, error) {
	email, err := normalizeEmail(email)
	if err != nil {
		return query.Account{}, err
	}
	hash, err := passwordHash(ctx, password)
	if err != nil {
		return query.Account{}, err
	}
	account := query.Account{ID: id.New("account"), Email: email, PasswordHash: hash, CreatedAt: time.Now().UnixMilli()}
	modules := db.OwnerModules()
	if actor != nil {
		modules = append(modules, db.Audit)
	}
	err = s.DB.Atomic(ctx, modules, func(tx *sql.Tx) error {
		if err := insertAccount(ctx, tx, &account); err != nil {
			return err
		}
		if actor != nil {
			return audit.Record(ctx, tx, *actor, "account.create", account.ID, nil, snapshot(account), nil)
		}
		return nil
	})
	return account, err
}

func (s Service) Login(ctx context.Context, email, password string) (query.Account, error) {
	if len(password) > 1024 || len(email) > 254 {
		return query.Account{}, ErrCredentials
	}
	release, err := passwordWork(ctx)
	if err != nil {
		return query.Account{}, err
	}
	defer release()
	account, err := s.DB.Q.AccountByEmail(ctx, strings.TrimSpace(email))
	if errors.Is(err, sql.ErrNoRows) {
		// Use the same work factor for unknown accounts.
		_, _ = HashPassword(password)
		return query.Account{}, ErrCredentials
	}
	if err != nil {
		return query.Account{}, err
	}
	if account.Disabled != 0 || !VerifyPassword(account.PasswordHash, password) {
		return query.Account{}, ErrCredentials
	}
	return account, nil
}

func (s Service) Issue(ctx context.Context, account string) (string, error) {
	token, err := randomToken()
	if err != nil {
		return "", err
	}
	result, err := s.DB.ExecContext(ctx, `INSERT INTO sessions(digest,account_id,expires_at)
	SELECT ?,id,? FROM accounts WHERE id=? AND disabled=0`, digest(token), time.Now().Add(s.Config.SessionTTL).UnixMilli(), account)
	if err != nil {
		return "", err
	}
	if count, err := result.RowsAffected(); err != nil || count == 0 {
		return "", errors.Join(ErrCredentials, err)
	}
	return token, nil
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

func (s Service) Authenticate(ctx context.Context, header string) (query.Account, error) {
	token, ok := strings.CutPrefix(header, "Bearer ")
	if !ok || len(token) != 64 {
		return query.Account{}, ErrCredentials
	}
	account, err := s.DB.Q.AccountBySession(ctx, query.AccountBySessionParams{Digest: digest(token), ExpiresAt: time.Now().UnixMilli()})
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrCredentials
	}
	return account, err
}

func (s Service) Revoke(ctx context.Context, header string) error {
	token, ok := strings.CutPrefix(header, "Bearer ")
	if !ok {
		return ErrCredentials
	}
	_, err := s.DB.ExecContext(ctx, "DELETE FROM sessions WHERE digest=?", digest(token))
	return err
}

var ErrAccountMissing = errors.New("registered account not found")

func insertAccount(ctx context.Context, tx *sql.Tx, account *query.Account) error {
	err := tx.QueryRowContext(ctx, `INSERT INTO accounts(id,email,password_hash,admin,created_at)
	VALUES(?,?,?,NOT EXISTS(SELECT 1 FROM accounts),?) ON CONFLICT(email) DO NOTHING RETURNING admin`,
		account.ID, account.Email, account.PasswordHash, account.CreatedAt).Scan(&account.Admin)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrEmailInUse
	}
	if err != nil {
		return err
	}
	return db.AddOwners(ctx, tx, account.ID)
}

func (s Service) Promote(ctx context.Context, email string) error {
	email = strings.ToLower(strings.TrimSpace(email))
	parsed, err := mail.ParseAddress(email)
	if err != nil || parsed.Address != email || len(email) > 254 {
		return ErrCredentials
	}
	return s.DB.Atomic(ctx, []db.Module{db.Audit}, func(tx *sql.Tx) error {
		value, err := query.New(tx).AccountByEmail(ctx, email)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrAccountMissing
		}
		if err != nil || value.Admin != 0 {
			return err
		}
		before := snapshot(value)
		if _, err := tx.ExecContext(ctx, "UPDATE accounts SET admin=1 WHERE id=?", value.ID); err != nil {
			return err
		}
		value.Admin = 1
		return audit.Record(ctx, tx, audit.Actor{Identity: "cli"}, "account.promote", value.ID, before, snapshot(value), nil)
	})
}
