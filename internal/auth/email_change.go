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

	"clara-cloud/ent"
	"clara-cloud/ent/account"
	"clara-cloud/ent/emailchange"
	"clara-cloud/ent/emailchangenotice"
	"clara-cloud/ent/session"
	"clara-cloud/internal/audit"
	"clara-cloud/internal/config"
)

const (
	emailCodeTTL     = 10 * time.Minute
	emailCodeRetry   = time.Minute
	emailCodeGuesses = 5
	emailNoticeTTL   = 24 * time.Hour
	emailNoticeRetry = 5 * time.Minute
)

var (
	ErrEmailChangeUnavailable = errors.New("站点尚未配置邮箱换绑")
	ErrEmailChangeCooldown    = errors.New("请等 60 秒再发送验证码")
	ErrEmailChangeCode        = errors.New("验证码无效、已过期或已达到尝试上限")
	ErrEmailChangeAddress     = errors.New("请输入与当前邮箱不同的有效邮箱")
	ErrEmailChangeDelivery    = errors.New("邮件暂时无法发送，请稍后重试")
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
		info = EmailChangeInfo{ID: id, ExpiresAt: now.Add(emailCodeTTL).UnixMilli(), RetryAt: now.Add(emailCodeRetry).UnixMilli()}
		return tx.EmailChange.Create().SetID(id).SetAccountID(owner.ID).SetSessionID(current.ID).
			SetOldEmail(owner.Email).SetNewEmail(newEmail).SetCodeDigest(e.codeDigest(id, code)).
			SetExpiresAt(0).SetRetryAt(info.RetryAt).Exec(ctx)
	})
	if err != nil {
		return EmailChangeInfo{}, err
	}
	body := "你的 Clara Cloud 邮箱换绑验证码为 " + code + "。验证码在 10 分钟内有效。\r\n\r\n如果你没有发起此请求，可以忽略这封邮件。\r\n"
	if err := e.send(ctx, newEmail, "Clara Cloud 邮箱换绑验证码", body); err != nil {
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
		if err := tx.EmailChangeNotice.Create().SetID(id).SetAccountID(value.ID).SetOldEmail(value.Email).
			SetNextAttemptAt(now.UnixMilli()).SetExpiresAt(now.Add(emailNoticeTTL).UnixMilli()).Exec(ctx); err != nil {
			return err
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
		var claimed int
		nextAttempt := e.now().Add(emailNoticeRetry).UnixMilli()
		err := e.auth.DB.Write(ctx, func(tx *ent.Tx) error {
			var err error
			claimed, err = tx.EmailChangeNotice.Update().Where(emailchangenotice.IDEQ(row.ID),
				emailchangenotice.NextAttemptAtEQ(row.NextAttemptAt), emailchangenotice.ExpiresAtGT(e.now().UnixMilli())).
				SetNextAttemptAt(nextAttempt).Save(ctx)
			return err
		})
		if err != nil {
			return err
		}
		if claimed == 0 {
			continue
		}
		body := "你的 Clara Cloud 账号邮箱已变更。\r\n\r\n如果这不是你的操作，请联系站点管理员。\r\n"
		if err := e.send(ctx, row.OldEmail, "Clara Cloud 账号邮箱已变更", body); err != nil {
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
