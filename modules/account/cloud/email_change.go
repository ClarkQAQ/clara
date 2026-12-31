package auth

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"math/big"
	"strings"
	"time"

	ent "clara/ent/cloud"
	"clara/ent/cloud/account"
	"clara/ent/cloud/emailchange"
	"clara/ent/cloud/emailchangenotice"
	"clara/ent/cloud/session"
	"clara/internal/apperror"
	"clara/internal/config"
	"clara/internal/i18n"
	"clara/internal/selected/audit/cloud"
	store "clara/internal/store/cloud"
)

const (
	emailCodeTTL     = 10 * time.Minute
	emailCodeRetry   = time.Minute
	emailCodeGuesses = 5
	emailNoticeTTL   = 24 * time.Hour
	emailNoticeRetry = 5 * time.Minute
)

var (
	ErrEmailChangeUnavailable = apperror.New("email_change_unavailable", "Email address changes are not configured")
	ErrEmailChangeCooldown    = apperror.New("email_change_cooldown", "Wait 60 seconds before requesting another verification code")
	ErrEmailChangeCode        = apperror.New("email_change_code_invalid", "The verification code is invalid, has expired, or has exceeded the attempt limit")
	ErrEmailChangeAddress     = apperror.New("email_change_address_invalid", "Enter a valid email address different from the current address")
	ErrEmailChangeDelivery    = apperror.New("email_change_delivery_failed", "Email delivery is temporarily unavailable. Try again later")
)

type EmailChanges struct {
	auth Service
	key  []byte
	send func(ctx context.Context, recipient, subject, body string) error
	now  func() time.Time
}

type EmailChangeInfo struct {
	ID        string
	ExpiresAt int64
	RetryAt   int64
}

func NewEmailChanges(auth Service, cfg config.Env) (*EmailChanges, error) {
	transport, err := newSMTPSender(cfg)
	if err != nil || transport == nil {
		return nil, err
	}
	key, err := base64.StdEncoding.Strict().DecodeString(cfg.SecretsConfigKey)
	if err != nil || len(key) != 32 {
		return nil, errors.New("email change requires a valid SECRETS_CONFIG_KEY")
	}
	transport.settings = auth.Settings
	return &EmailChanges{auth: auth, key: key, send: transport.send, now: time.Now}, nil
}

func (e *EmailChanges) codeDigest(id, code string) []byte {
	mac := hmac.New(sha256.New, e.key)
	mac.Write([]byte("clara-email-change\x00" + id + "\x00" + code))
	return mac.Sum(nil)
}

func (e *EmailChanges) Begin(ctx context.Context, authorization, newEmail string) (EmailChangeInfo, error) {
	if e == nil {
		return EmailChangeInfo{}, ErrEmailChangeUnavailable
	}
	newEmail, err := normalizeEmail(newEmail)
	if err != nil {
		return EmailChangeInfo{}, ErrEmailChangeAddress
	}
	if err := e.auth.checkSessionAdmission(ctx, sessionDigest(authorization)); err != nil {
		return EmailChangeInfo{}, err
	}
	id, err := randomToken()
	if err != nil {
		return EmailChangeInfo{}, err
	}
	number, err := rand.Int(rand.Reader, big.NewInt(1_000_000))
	if err != nil {
		return EmailChangeInfo{}, err
	}
	code := fmt.Sprintf("%06d", number.Int64())
	var info EmailChangeInfo
	var messages i18n.Catalog
	err = e.auth.write(ctx, func(tx *ent.Tx) error {
		owner, current, err := e.auth.securitySession(ctx, tx, authorization, true)
		if err != nil {
			return err
		}
		if strings.EqualFold(owner.Email, newEmail) {
			return ErrEmailChangeAddress
		}
		now := e.now()
		prior, err := tx.EmailChange.Query().Where(emailchange.AccountIDEQ(owner.ID)).Only(ctx)
		if err == nil {
			if prior.RetryAt > now.UnixMilli() {
				return ErrEmailChangeCooldown
			}
			if err := tx.EmailChange.DeleteOneID(prior.ID).Exec(ctx); err != nil {
				return err
			}
		} else if !ent.IsNotFound(err) {
			return err
		}
		inUse, err := tx.Account.Query().Where(account.EmailEqualFold(newEmail)).Exist(ctx)
		if err != nil {
			return err
		}
		if inUse {
			return ErrEmailInUse
		}
		messages, err = store.AccountMessages(ctx, tx.AccountPreference, owner.ID)
		if err != nil {
			return err
		}
		info = EmailChangeInfo{ID: id, ExpiresAt: now.Add(emailCodeTTL).UnixMilli(), RetryAt: now.Add(emailCodeRetry).UnixMilli()}
		return tx.EmailChange.Create().SetID(id).SetAccountID(owner.ID).SetSessionID(current.ID).
			SetOldEmail(owner.Email).SetNewEmail(newEmail).SetCodeDigest(e.codeDigest(id, code)).
			SetExpiresAt(0).SetRetryAt(info.RetryAt).Exec(ctx)
	})
	if err != nil {
		return EmailChangeInfo{}, err
	}
	body := messages.Format(i18n.EmailCodeBody, map[string]string{"code": code, "minutes": fmt.Sprintf("%d", emailCodeTTL/time.Minute)})
	if err := e.send(ctx, newEmail, messages.Text(i18n.EmailCodeSubject), body); err != nil {
		return EmailChangeInfo{}, ErrEmailChangeDelivery
	}
	err = e.auth.DB.Write(ctx, func(tx *ent.Tx) error {
		if info.ExpiresAt <= e.now().UnixMilli() {
			return ErrEmailChangeDelivery
		}
		updated, err := tx.EmailChange.Update().Where(emailchange.IDEQ(id), emailchange.ExpiresAtEQ(0)).
			SetExpiresAt(info.ExpiresAt).Save(ctx)
		if err == nil && updated == 0 {
			return ErrEmailChangeDelivery
		}
		return err
	})
	if err != nil {
		return EmailChangeInfo{}, err
	}
	return info, nil
}

func (e *EmailChanges) Confirm(ctx context.Context, authorization, id, code string) (*ent.Account, error) {
	if e == nil {
		return nil, ErrEmailChangeUnavailable
	}
	if len(id) != 64 || len(code) != 6 || strings.IndexFunc(code, func(c rune) bool { return c < '0' || c > '9' }) >= 0 {
		return nil, ErrEmailChangeCode
	}
	if err := e.auth.checkSessionAdmission(ctx, sessionDigest(authorization)); err != nil {
		return nil, err
	}
	var owner *ent.Account
	var wrongCode bool
	err := e.auth.write(ctx, func(tx *ent.Tx) error {
		value, current, err := e.auth.securitySession(ctx, tx, authorization, false)
		if err != nil {
			return err
		}
		row, err := tx.EmailChange.Query().Where(emailchange.IDEQ(id), emailchange.AccountIDEQ(value.ID),
			emailchange.SessionIDEQ(current.ID)).Only(ctx)
		if ent.IsNotFound(err) {
			return ErrEmailChangeCode
		}
		if err != nil {
			return err
		}
		now := e.now()
		if row.ExpiresAt <= now.UnixMilli() || row.Attempts >= emailCodeGuesses || row.OldEmail != value.Email {
			return ErrEmailChangeCode
		}
		if !hmac.Equal(row.CodeDigest, e.codeDigest(id, code)) {
			wrongCode = true
			return tx.EmailChange.UpdateOneID(id).AddAttempts(1).Exec(ctx)
		}
		inUse, err := tx.Account.Query().Where(account.EmailEqualFold(row.NewEmail), account.IDNEQ(value.ID)).Exist(ctx)
		if err != nil {
			return err
		}
		if inUse {
			return ErrEmailInUse
		}
		owner, err = tx.Account.UpdateOneID(value.ID).SetEmail(row.NewEmail).Save(ctx)
		if err != nil {
			return err
		}
		if err := tx.EmailChange.UpdateOneID(id).SetExpiresAt(0).Exec(ctx); err != nil {
			return err
		}
		revoked, err := tx.Session.Delete().Where(session.AccountIDEQ(value.ID), session.IDNEQ(current.ID)).Exec(ctx)
		if err != nil {
			return err
		}
		if value.Email != "" {
			if err := tx.EmailChangeNotice.Create().SetID(id).SetAccountID(value.ID).SetOldEmail(value.Email).
				SetNextAttemptAt(now.UnixMilli()).SetExpiresAt(now.Add(emailNoticeTTL).UnixMilli()).Exec(ctx); err != nil {
				return err
			}
		}
		return audit.Record(ctx, tx, audit.Actor{Identity: value.ID}, "account.email.change", value.ID, nil, nil,
			map[string]int{"revoked_sessions": revoked})
	})
	if err != nil {
		return nil, err
	}
	if wrongCode {
		return nil, ErrEmailChangeCode
	}
	return owner.Unwrap(), nil
}

func (e *EmailChanges) DeliverNotifications(ctx context.Context) error {
	if e == nil {
		return nil
	}
	now := e.now().UnixMilli()
	rows, err := e.auth.DB.EmailChangeNotice.Query().Where(emailchangenotice.NextAttemptAtLTE(now), emailchangenotice.ExpiresAtGT(now)).
		Order(emailchangenotice.ByNextAttemptAt(), emailchangenotice.ByID()).Limit(10).All(ctx)
	if err != nil {
		return err
	}
	var deliveryFailed bool
	for _, row := range rows {
		var messages i18n.Catalog
		nextAttempt := e.now().Add(emailNoticeRetry).UnixMilli()
		err := e.auth.DB.Write(ctx, func(tx *ent.Tx) error {
			claimed, err := tx.EmailChangeNotice.Update().Where(emailchangenotice.IDEQ(row.ID),
				emailchangenotice.NextAttemptAtEQ(row.NextAttemptAt), emailchangenotice.ExpiresAtGT(e.now().UnixMilli())).
				SetNextAttemptAt(nextAttempt).Save(ctx)
			if err != nil || claimed == 0 {
				return err
			}
			messages, err = store.AccountMessages(ctx, tx.AccountPreference, row.AccountID)
			return err
		})
		if err != nil {
			return err
		}
		if messages == nil {
			continue
		}
		if err := e.send(ctx, row.OldEmail, messages.Text(i18n.EmailChangedSubject), messages.Text(i18n.EmailChangedBody)); err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			deliveryFailed = true
			continue
		}
		if err := e.auth.DB.Write(ctx, func(tx *ent.Tx) error {
			_, err := tx.EmailChangeNotice.Delete().Where(emailchangenotice.IDEQ(row.ID),
				emailchangenotice.NextAttemptAtEQ(nextAttempt)).Exec(ctx)
			return err
		}); err != nil {
			return err
		}
	}
	if deliveryFailed {
		return ErrEmailChangeDelivery
	}
	return nil
}
