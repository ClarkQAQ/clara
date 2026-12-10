package auth

import (
	"context"
	"strings"
	"time"

	"clara/internal/audit"
	"clara/internal/db/ent"
	entaccount "clara/internal/db/ent/account"
	"clara/internal/db/ent/apikey"
	"clara/internal/db/ent/desktoplogincode"
	"clara/internal/db/ent/emailchange"
	"clara/internal/db/ent/emailchangenotice"
	"clara/internal/db/ent/logingrant"
	"clara/internal/db/ent/nostrauthevent"
	"clara/internal/db/ent/nostrchallenge"
	"clara/internal/db/ent/session"
	"clara/internal/db/entstore"
	entsql "entgo.io/ent/dialect/sql"
)

func (s Service) APIKey(ctx context.Context, accountID string) (KeyInfo, error) {
	value, err := s.DB.APIKey.Query().Where(apikey.AccountIDEQ(accountID)).Only(ctx)
	if ent.IsNotFound(err) {
		return KeyInfo{}, nil
	}
	if err != nil {
		return KeyInfo{}, err
	}
	return KeyInfo{LastFour: value.LastFour, CreatedAt: value.CreatedAt}, nil
}

func (s Service) RotateKey(ctx context.Context, actor audit.Actor) (string, KeyInfo, error) {
	value, err := randomToken()
	if err != nil {
		return "", KeyInfo{}, err
	}
	token := "clara_" + value
	info := KeyInfo{LastFour: token[len(token)-4:], CreatedAt: time.Now().UnixMilli()}
	err = s.write(ctx, func(tx *ent.Tx) error {
		removed, err := tx.APIKey.Delete().Where(apikey.AccountIDEQ(actor.Identity)).Exec(ctx)
		if err != nil {
			return err
		}
		if err := tx.APIKey.Create().SetID(digest(token)).SetAccountID(actor.Identity).
			SetLastFour(info.LastFour).SetCreatedAt(info.CreatedAt).Exec(ctx); err != nil {
			return err
		}
		return audit.Record(ctx, tx, actor, "account.api_key.rotate", actor.Identity,
			map[string]bool{"configured": removed != 0}, map[string]any{"configured": true, "created_at": info.CreatedAt}, nil)
	})
	if err != nil {
		return "", KeyInfo{}, err
	}
	return token, info, nil
}

func (s Service) AuthenticateKey(ctx context.Context, header string) (string, error) {
	token, ok := strings.CutPrefix(header, "Bearer ")
	if !ok || !strings.HasPrefix(token, "clara_") || len(token) != 70 {
		return "", ErrCredentials
	}
	accountID, err := s.DB.APIKeyAccount(ctx, digest(token))
	if ent.IsNotFound(err) {
		return "", ErrCredentials
	}
	if err != nil {
		return "", err
	}
	if _, err := s.accountProfile(ctx, accountID); err != nil {
		return "", err
	}
	return accountID, nil
}

func (s Service) Sessions(ctx context.Context, accountID, authorization string) ([]SessionInfo, error) {
	rows, err := s.DB.Session.Query().Where(session.AccountIDEQ(accountID), session.ExpiresAtGT(time.Now().UnixMilli())).
		Order(session.ByExpiresAt(entsql.OrderDesc()), session.ByID()).All(ctx)
	if err != nil {
		return nil, err
	}
	var result []SessionInfo
	current := sessionDigest(authorization)
	for _, row := range rows {
		result = append(result, SessionInfo{
			ID: row.ID, Expires: row.ExpiresAt, Current: row.ID == current,
			Browser: row.Browser, Platform: row.Platform, DeviceName: row.DeviceName, SignedInAt: row.SignedInAt,
			Desktop: row.Desktop, Delegated: row.OriginID != "",
			BrowserClient: !row.Desktop && row.OriginID == "" && (row.ClientID != "" || row.Browser != "" || row.Platform != ""),
		})
	}
	return result, nil
}

func (s Service) RevokeSession(ctx context.Context, actor audit.Actor, key string) error {
	return s.write(ctx, func(tx *ent.Tx) error {
		err := tx.Session.DeleteOneID(key).Where(session.AccountIDEQ(actor.Identity)).Exec(ctx)
		if ent.IsNotFound(err) {
			return nil
		}
		if err != nil {
			return err
		}
		return audit.Record(ctx, tx, actor, "account.session.revoke", actor.Identity,
			map[string]bool{"active": true}, map[string]bool{"active": false}, nil)
	})
}

func (s Service) ChangePassword(ctx context.Context, value *ent.Account, actor audit.Actor, old, password, authorization string) error {
	if actor.Origin != "" {
		return ErrDelegatedSession
	}
	release, err := passwordWork(ctx)
	if err != nil {
		return err
	}
	defer release()
	if len(old) > 1024 || len(password) < 10 || len(password) > 1024 || !VerifyPassword(value.PasswordHash, old) {
		return ErrCredentials
	}
	hash, err := HashPassword(password)
	if err != nil {
		return err
	}
	return s.write(ctx, func(tx *ent.Tx) error {
		_, login, err := s.securitySession(ctx, tx, authorization, false)
		if err != nil {
			return err
		}
		changed, err := tx.Account.Update().Where(entaccount.IDEQ(value.ID), entaccount.PasswordHashEQ(value.PasswordHash)).
			SetPasswordHash(hash).Save(ctx)
		if err != nil {
			return err
		}
		if changed == 0 {
			return ErrCredentials
		}
		removed, err := tx.Session.Delete().Where(session.AccountIDEQ(value.ID), session.IDNEQ(login.ID)).Exec(ctx)
		if err != nil {
			return err
		}
		return audit.Record(ctx, tx, actor, "account.password.change", value.ID, nil, nil, map[string]int{"revoked_sessions": removed})
	})
}

func (s Service) Actor(ctx context.Context, authorization, identity string) (audit.Actor, error) {
	row, _, err := s.sessionProfile(ctx, authorization)
	if err != nil {
		return audit.Actor{}, err
	}
	if row.AccountID != identity {
		return audit.Actor{}, ErrCredentials
	}
	return audit.Actor{Origin: row.OriginID, Identity: identity}, nil
}

func (s Service) LiveActor(ctx context.Context, authorization, identity string) (audit.Actor, error) {
	token := strings.TrimPrefix(authorization, "Bearer ")
	row, err := s.DB.Session.Query().Where(session.IDEQ(digest(token)),
		session.AccountIDEQ(identity), session.ExpiresAtGT(time.Now().UnixMilli())).Only(ctx)
	if ent.IsNotFound(err) {
		return audit.Actor{}, ErrCredentials
	}
	if err != nil {
		return audit.Actor{}, err
	}
	return audit.Actor{Origin: row.OriginID, Identity: identity}, nil
}

func (s Service) PruneCredentials(ctx context.Context, cutoff time.Time) error {
	return s.write(ctx, func(tx *ent.Tx) error {
		expired := cutoff.UnixMilli()
		if err := entstore.PruneExpiredSessions(ctx, tx, cutoff); err != nil {
			return err
		}
		if _, err := tx.LoginGrant.Delete().Where(logingrant.ExpiresAtLTE(expired)).Exec(ctx); err != nil {
			return err
		}
		if _, err := tx.DesktopLoginCode.Delete().Where(desktoplogincode.ExpiresAtLTE(expired)).Exec(ctx); err != nil {
			return err
		}
		if _, err := tx.NostrChallenge.Delete().Where(nostrchallenge.ExpiresAtLTE(expired)).Exec(ctx); err != nil {
			return err
		}
		if _, err := tx.NostrAuthEvent.Delete().Where(nostrauthevent.ExpiresAtLTE(expired)).Exec(ctx); err != nil {
			return err
		}
		if _, err := tx.EmailChange.Delete().Where(emailchange.ExpiresAtLTE(expired), emailchange.RetryAtLTE(expired)).Exec(ctx); err != nil {
			return err
		}
		_, err := tx.EmailChangeNotice.Delete().Where(emailchangenotice.ExpiresAtLTE(expired)).Exec(ctx)
		return err
	})
}

type KeyInfo struct {
	LastFour  string
	CreatedAt int64
}

type SessionInfo struct {
	ID            string
	Expires       int64
	Current       bool
	Browser       string
	Platform      string
	DeviceName    string
	SignedInAt    int64
	Desktop       bool
	Delegated     bool
	BrowserClient bool
}
