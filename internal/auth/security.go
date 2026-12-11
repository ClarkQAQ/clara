package auth

import (
	"context"
	"strings"
	"time"

	"clara/internal/apperror"
	"clara/internal/db/ent"
	"clara/internal/db/ent/account"
	"clara/internal/db/ent/oidcidentity"
	"clara/internal/db/ent/passkey"
	"clara/internal/db/ent/session"
)

const securityVerificationTTL = 5 * time.Minute

var (
	ErrSecurityVerification = apperror.New("security_verification_required", "Verify your identity again")
	ErrSecurityPassword     = apperror.New("security_password_invalid", "The current password is incorrect")
	ErrDelegatedSession     = apperror.New("delegated_session_forbidden", "A delegated session cannot change account security settings")
	ErrLastLoginMethod      = apperror.New("last_login_method", "Add another usable sign-in method first")
)

func sessionDigest(authorization string) string {
	token, ok := strings.CutPrefix(authorization, "Bearer ")
	if !ok || len(token) != 64 {
		return ""
	}
	return digest(token)
}

func findSecuritySession(ctx context.Context, db *ent.Client, id string) (*ent.Account, *ent.Session, error) {
	row, err := db.Session.Query().Where(session.IDEQ(id), session.ExpiresAtGT(time.Now().UnixMilli()),
		session.HasAccountWith(account.DisabledEQ(false))).WithAccount().Only(ctx)
	if ent.IsNotFound(err) {
		return nil, nil, ErrCredentials
	}
	if err != nil {
		return nil, nil, err
	}
	value, err := row.Edges.AccountOrErr()
	return value, row, err
}

func securityVerified(row *ent.Session) bool {
	now := time.Now()
	return row.OriginID == "" && row.SecurityVerifiedAt > now.Add(-securityVerificationTTL).UnixMilli() &&
		row.SecurityVerifiedAt <= now.UnixMilli()
}

type SecurityState struct {
	AccountID            string
	NostrPubkey          string
	HasPassword          bool
	AllowChanges         bool
	RecentlyVerified     bool
	AuthenticatorEnabled bool
}

func (s Service) SecurityState(ctx context.Context, authorization string) (SecurityState, error) {
	value, row, err := findSecuritySession(ctx, s.DB.Client, sessionDigest(authorization))
	if err != nil {
		return SecurityState{}, err
	}
	if err := s.checkAdmissionSource(ctx, row.NostrPubkey, row.AccountID, row.OriginID); err != nil {
		return SecurityState{}, err
	}
	enabled, err := authenticatorEnabled(ctx, s.DB.Client, value.ID)
	if err != nil {
		return SecurityState{}, err
	}
	return SecurityState{
		AccountID: value.ID, NostrPubkey: value.NostrPubkey, HasPassword: value.PasswordHash != "",
		AllowChanges: row.OriginID == "", RecentlyVerified: securityVerified(row), AuthenticatorEnabled: enabled,
	}, nil
}

func (s Service) securitySession(ctx context.Context, tx *ent.Tx, authorization string, requireRecent bool) (*ent.Account, *ent.Session, error) {
	if tx != nil {
		return directSecuritySession(ctx, tx.Client(), sessionDigest(authorization), requireRecent)
	}
	owner, login, err := directSecuritySession(ctx, s.DB.Client, sessionDigest(authorization), requireRecent)
	if err != nil {
		return nil, nil, err
	}
	if err := s.checkAdmissionSource(ctx, login.NostrPubkey, login.AccountID, login.OriginID); err != nil {
		return nil, nil, err
	}
	return owner, login, nil
}

func directSecuritySession(ctx context.Context, db *ent.Client, id string, requireRecent bool) (*ent.Account, *ent.Session, error) {
	value, row, err := findSecuritySession(ctx, db, id)
	if err != nil {
		return nil, nil, err
	}
	if row.OriginID != "" {
		return nil, nil, ErrDelegatedSession
	}
	if requireRecent && !securityVerified(row) {
		return nil, nil, ErrSecurityVerification
	}
	return value, row, nil
}

func (s Service) VerifySecurityPassword(ctx context.Context, authorization, password string) error {
	value, _, err := s.securitySession(ctx, nil, authorization, false)
	if err != nil {
		return err
	}
	if len(password) > 1024 || value.PasswordHash == "" {
		return ErrSecurityPassword
	}
	release, err := passwordWork(ctx)
	if err != nil {
		return err
	}
	valid := VerifyPassword(value.PasswordHash, password)
	release()
	if !valid {
		return ErrSecurityPassword
	}
	return s.write(ctx, func(tx *ent.Tx) error {
		current, row, err := s.securitySession(ctx, tx, authorization, false)
		if err != nil {
			return err
		}
		if current.PasswordHash != value.PasswordHash {
			return ErrSecurityPassword
		}
		return markSecurityVerified(ctx, tx, row.ID)
	})
}

func markSecurityVerified(ctx context.Context, tx *ent.Tx, id string) error {
	return tx.Session.UpdateOneID(id).SetSecurityVerifiedAt(time.Now().UnixMilli()).Exec(ctx)
}

func (s Service) hasLoginMethod(ctx context.Context, tx *ent.Tx, value *ent.Account, rpID string, issuers []string) (bool, error) {
	if (value.Email != "" && value.PasswordHash != "") || (value.NostrPubkey != "" && s.NostrEnabled()) {
		return true, nil
	}
	if rpID != "" {
		found, err := tx.Passkey.Query().Where(passkey.AccountIDEQ(value.ID), passkey.RpIDEQ(rpID)).Exist(ctx)
		if err != nil || found {
			return found, err
		}
	}
	if len(issuers) == 0 {
		return false, nil
	}
	return tx.OIDCIdentity.Query().Where(oidcidentity.AccountIDEQ(value.ID), oidcidentity.IssuerIn(issuers...)).Exist(ctx)
}
