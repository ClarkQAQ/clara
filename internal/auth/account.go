package auth

import (
	"context"
	"strings"
	"time"

	"clara/internal/apperror"
	"clara/internal/audit"
	"clara/internal/db/ent"
	entaccount "clara/internal/db/ent/account"
	"clara/internal/db/ent/apikey"
	"clara/internal/db/ent/desktoplogincode"
	"clara/internal/db/ent/emailchange"
	"clara/internal/db/ent/emailchangenotice"
	"clara/internal/db/ent/logingrant"
	"clara/internal/db/ent/mfachallenge"
	"clara/internal/db/ent/nostrauthevent"
	"clara/internal/db/ent/nostrchallenge"
	"clara/internal/db/ent/session"
	"clara/internal/db/entstore"
	"clara/internal/secret"
)

func (s Service) LookupAPIKey(ctx context.Context, accountID string) (KeyInfo, error) {
	return s.readAPIKey(ctx, s.DB.APIKey, accountID)
}

func (s Service) APIKey(ctx context.Context, accountID string) (KeyInfo, error) {
	info, err := s.LookupAPIKey(ctx, accountID)
	if err != nil || info.Token != "" {
		return info, err
	}
	err = s.write(ctx, func(tx *ent.Tx) error {
		var err error
		info, err = s.readAPIKey(ctx, tx.APIKey, accountID)
		if err != nil || info.Token != "" {
			return err
		}
		info, _, err = s.replaceAPIKey(ctx, tx, accountID)
		return err
	})
	if err != nil {
		return KeyInfo{}, err
	}
	return info, nil
}

func (s Service) readAPIKey(ctx context.Context, keys *ent.APIKeyClient, accountID string) (KeyInfo, error) {
	box, err := s.apiKeyBox()
	if err != nil {
		return KeyInfo{}, err
	}
	value, err := keys.Query().Where(apikey.AccountIDEQ(accountID)).Only(ctx)
	if ent.IsNotFound(err) {
		return KeyInfo{}, nil
	}
	if err != nil {
		return KeyInfo{}, err
	}
	info := KeyInfo{LastFour: value.LastFour, CreatedAt: value.CreatedAt}
	token, err := box.OpenText(apiKeyScope(accountID), value.Ciphertext)
	if err == nil && digest(token) == value.ID {
		info.Token = token
	}
	return info, nil
}

func (s Service) apiKeyBox() (*secret.Box, error) {
	box, err := secret.New(s.Config.SecretsConfigKey)
	if err == nil && box == nil {
		return nil, secret.ErrUnavailable
	}
	return box, err
}

func apiKeyScope(accountID string) string { return "account.api_key:" + accountID }

func (s Service) createAPIKey(ctx context.Context, tx *ent.Tx, accountID string) (KeyInfo, error) {
	box, err := s.apiKeyBox()
	if err != nil {
		return KeyInfo{}, err
	}
	value, err := randomToken()
	if err != nil {
		return KeyInfo{}, err
	}
	token := "clara_" + value
	ciphertext, err := box.SealText(apiKeyScope(accountID), token)
	if err != nil {
		return KeyInfo{}, err
	}
	info := KeyInfo{Token: token, LastFour: token[len(token)-4:], CreatedAt: time.Now().UnixMilli()}
	err = tx.APIKey.Create().SetID(digest(token)).SetAccountID(accountID).SetCiphertext(ciphertext).
		SetLastFour(info.LastFour).SetCreatedAt(info.CreatedAt).Exec(entstore.WithoutDebugLogging(ctx))
	if err != nil {
		return KeyInfo{}, err
	}
	return info, nil
}

func (s Service) BackfillAPIKeys(ctx context.Context) error {
	const batchSize = 128
	for {
		var count int
		err := s.write(ctx, func(tx *ent.Tx) error {
			ids, err := tx.Account.Query().Where(entaccount.Not(entaccount.HasAPIKeys())).
				Order(entaccount.ByID()).Limit(batchSize).IDs(ctx)
			if err != nil {
				return err
			}
			count = len(ids)
			for _, id := range ids {
				if _, err := s.createAPIKey(ctx, tx, id); err != nil {
					return err
				}
			}
			return nil
		})
		if err != nil || count < batchSize {
			return err
		}
	}
}

func (s Service) RotateKey(ctx context.Context, actor audit.Actor) (string, KeyInfo, error) {
	var info KeyInfo
	err := s.write(ctx, func(tx *ent.Tx) error {
		var previous bool
		var err error
		info, previous, err = s.replaceAPIKey(ctx, tx, actor.Identity)
		if err != nil {
			return err
		}
		return audit.Record(ctx, tx, actor, "account.api_key.rotate", actor.Identity,
			map[string]bool{"configured": previous}, map[string]any{"configured": true, "created_at": info.CreatedAt}, nil)
	})
	if err != nil {
		return "", KeyInfo{}, err
	}
	return info.Token, info, nil
}

func (s Service) replaceAPIKey(ctx context.Context, tx *ent.Tx, accountID string) (KeyInfo, bool, error) {
	removed, err := tx.APIKey.Delete().Where(apikey.AccountIDEQ(accountID)).Exec(ctx)
	if err != nil {
		return KeyInfo{}, false, err
	}
	info, err := s.createAPIKey(ctx, tx, accountID)
	return info, removed != 0, err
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

var ErrPasswordEmailRequired = apperror.New("password_email_required", "Add a sign-in email before setting a password")

func (s Service) ChangePassword(ctx context.Context, value *ent.Account, actor audit.Actor, old, password, authorization string) error {
	if actor.Origin != "" {
		return ErrDelegatedSession
	}
	if len(old) > 1024 || len(password) < 10 || len(password) > 1024 {
		return ErrCredentials
	}
	firstPassword := value.PasswordHash == ""
	if firstPassword {
		if old != "" {
			return ErrCredentials
		}
		if value.Email == "" {
			return ErrPasswordEmailRequired
		}
		if _, _, err := s.securitySession(ctx, nil, authorization, true); err != nil {
			return err
		}
	}
	release, err := passwordWork(ctx)
	if err != nil {
		return err
	}
	defer release()
	if !firstPassword && !VerifyPassword(value.PasswordHash, old) {
		return ErrCredentials
	}
	hash, err := HashPassword(password)
	if err != nil {
		return err
	}
	return s.write(ctx, func(tx *ent.Tx) error {
		current, login, err := s.securitySession(ctx, tx, authorization, firstPassword)
		if err != nil {
			return err
		}
		if current.ID != value.ID {
			return ErrCredentials
		}
		current, err = s.DB.LockAccount(ctx, tx, current.ID)
		if err != nil {
			return err
		}
		if current.PasswordHash != value.PasswordHash {
			return ErrCredentials
		}
		if firstPassword && current.Email == "" {
			return ErrPasswordEmailRequired
		}
		if err := tx.Account.UpdateOneID(current.ID).SetPasswordHash(hash).Exec(ctx); err != nil {
			return err
		}
		removed, err := tx.Session.Delete().Where(session.AccountIDEQ(value.ID), session.IDNEQ(login.ID)).Exec(ctx)
		if err != nil {
			return err
		}
		ctx = audit.WithSessionClient(ctx, audit.ClientForSession(login))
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
		if _, err := tx.MFAChallenge.Delete().Where(mfachallenge.ExpiresAtLTE(expired)).Exec(ctx); err != nil {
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
	Token     string
	LastFour  string
	CreatedAt int64
}
