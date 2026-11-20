package auth

import (
	"context"
	"errors"
	"strings"
	"time"

	"clara-cloud/ent"
	"clara-cloud/ent/account"
	"clara-cloud/ent/oidcidentity"
	"clara-cloud/ent/passkey"
	"clara-cloud/ent/session"
)

const securityVerificationTTL = 5 * time.Minute

var (
	ErrSecurityVerification = errors.New("请重新验证身份")
	ErrSecurityPassword     = errors.New("当前密码不正确")
	ErrDelegatedSession     = errors.New("代登录会话无法修改账号安全设置")
	ErrLastLoginMethod      = errors.New("请先添加另一种可用的登录方式")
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
	AccountID        string
	HasPassword      bool
	AllowChanges     bool
	RecentlyVerified bool
}

func (s Service) SecurityState(ctx context.Context, authorization string) (SecurityState, error) {
	value, row, err := findSecuritySession(ctx, s.DB.Client, sessionDigest(authorization))
	if err != nil {
		return SecurityState{}, err
	}
	return SecurityState{
		AccountID: value.ID, HasPassword: value.PasswordHash != "",
		AllowChanges: row.OriginID == "", RecentlyVerified: securityVerified(row),
	}, nil
}

func (s Service) securitySession(ctx context.Context, tx *ent.Tx, authorization string, requireRecent bool) (*ent.Account, *ent.Session, error) {
	db := s.DB.Client
	if tx != nil {
		db = tx.Client()
	}
	return directSecuritySession(ctx, db, sessionDigest(authorization), requireRecent)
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
	if value.PasswordHash != "" {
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
