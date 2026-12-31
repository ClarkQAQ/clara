package billing

import (
	"context"
	"crypto/rand"
	"strings"
	"time"

	ent "clara/ent/cloud"
	bo "clara/ent/cloud/billingorder"
	rc "clara/ent/cloud/redemptioncode"
	"clara/internal/apperror"
	"clara/internal/selected/audit/cloud"
	"entgo.io/ent/dialect"
)

var (
	ErrCodeInvalid = apperror.Wrap(ErrInvalid, "redemption_invalid", "The code is not valid", nil)
	ErrCodeExpired = apperror.Wrap(ErrInvalid, "redemption_expired", "The code has expired", nil)
	ErrCodeLimit   = apperror.Wrap(ErrInvalid, "redemption_limit", "Redemption limit reached", nil)
	ErrCodeExists  = apperror.Wrap(ErrInvalid, "redemption_exists", "The code already exists", nil)
)

type Code struct {
	Code, TierID, Amount           string
	Duration                       time.Duration
	Permanent                      bool
	Monthly                        bool
	MaxUses, PerAccount, ExpiresAt int64
}

func normalizeCode(value string) string { return strings.ToUpper(strings.TrimSpace(value)) }

func (s Service) CreateCode(ctx context.Context, actor audit.Actor, c Code) (*ent.RedemptionCode, error) {
	c.Code = normalizeCode(c.Code)
	if c.Code == "" {
		c.Code = normalizeCode(rand.Text())
	}
	at := s.timeNow()
	if !stableID.MatchString(c.Code) || c.MaxUses < 0 || c.PerAccount < 0 || c.ExpiresAt != 0 && c.ExpiresAt <= at {
		return nil, ErrCodeInvalid
	}
	var row *ent.RedemptionCode
	err := s.DB.Write(ctx, func(tx *ent.Tx) error {
		if c.TierID != "" {
			settings, err := s.accountSettings(ctx, tx)
			if err != nil {
				return err
			}
			t, ok := settings.tier(c.TierID)
			if !ok || t.Archived || c.Amount != "" || c.Permanent && c.Duration != 0 || !validTierTerm(t, c.Duration, c.Monthly, c.Permanent) {
				return ErrCodeInvalid
			}
			if c.Duration == 0 && !c.Permanent {
				c.Duration = t.DefaultDuration
				c.Permanent = t.NoExpiration
				c.Monthly = t.Monthly
			}
			if !c.Monthly && !c.Permanent && !validDuration(c.Duration) {
				return ErrCodeInvalid
			}
		} else {
			amount, err := ParseAmount(c.Amount)
			if err != nil || amount.Sign() <= 0 || c.Duration != 0 || c.Permanent || c.Monthly {
				return ErrCodeInvalid
			}
			c.Amount = FormatAmount(amount)
		}
		var err error
		row, err = tx.RedemptionCode.Create().SetCode(c.Code).SetTierID(c.TierID).
			SetDurationMs(c.Duration.Milliseconds()).SetMonthly(c.Monthly).SetAmount(c.Amount).
			SetMaxUses(c.MaxUses).SetPerAccount(c.PerAccount).
			SetExpiresAt(c.ExpiresAt).SetCreatedAt(at).Save(ctx)
		if ent.IsConstraintError(err) {
			return ErrCodeExists
		}
		if err != nil {
			return err
		}
		return audit.Record(ctx, tx, actor, "billing.code.create", row.Code, nil, row, nil)
	})
	return row, err
}

func (s Service) SetCodeDisabled(ctx context.Context, actor audit.Actor, code string, disabled bool) (*ent.RedemptionCode, error) {
	var result *ent.RedemptionCode
	err := s.DB.Write(ctx, func(tx *ent.Tx) error {
		row, err := s.lookupCode(ctx, tx, normalizeCode(code), true)
		if err != nil {
			return err
		}
		result, err = tx.RedemptionCode.UpdateOneID(row.ID).SetDisabled(disabled).Save(ctx)
		if err != nil {
			return err
		}
		return audit.Record(ctx, tx, actor, "billing.code.status", row.Code, row.Disabled, disabled, nil)
	})
	return result, err
}

const pageSize = 50

func (s Service) ListCodes(ctx context.Context, search string, before int64) ([]*ent.RedemptionCode, int64, error) {
	q := s.DB.RedemptionCode.Query()
	if search != "" {
		q.Where(rc.CodeContains(normalizeCode(search)))
	}
	if before != 0 {
		q.Where(rc.IDLT(before))
	}
	rows, err := q.Order(ent.Desc(rc.FieldID)).Limit(pageSize + 1).All(ctx)
	if len(rows) > pageSize {
		return rows[:pageSize], rows[pageSize-1].ID, err
	}
	return rows, 0, err
}

func (s Service) lookupCode(ctx context.Context, tx *ent.Tx, code string, lock bool) (*ent.RedemptionCode, error) {
	q := tx.RedemptionCode.Query().Where(rc.CodeEQ(code))
	if lock && s.DB.Dialect() == dialect.Postgres {
		q.ForUpdate()
	}
	c, err := q.Only(ctx)
	if ent.IsNotFound(err) {
		return nil, ErrCodeInvalid
	}
	return c, err
}

func (s Service) redeemable(ctx context.Context, tx *ent.Tx, account, code string, at int64, lock bool) (*ent.RedemptionCode, error) {
	c, err := s.lookupCode(ctx, tx, code, lock)
	if err != nil {
		return nil, err
	}
	if c.Disabled {
		return nil, ErrCodeInvalid
	}
	if c.ExpiresAt > 0 && at >= c.ExpiresAt {
		return nil, ErrCodeExpired
	}
	if c.MaxUses > 0 && c.Used >= c.MaxUses {
		return nil, ErrCodeLimit
	}
	if c.PerAccount > 0 {
		n, err := tx.BillingOrder.Query().Where(bo.AccountIDEQ(account), bo.CodeEQ(code), bo.StateEQ("succeeded")).Count(ctx)
		if err != nil {
			return nil, err
		}
		if int64(n) >= c.PerAccount {
			return nil, ErrCodeLimit
		}
	}
	return c, nil
}
