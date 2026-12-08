package billing

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math/big"
	"strings"
	"time"

	"clara/internal/apperror"
	"clara/internal/audit"
	"clara/internal/db/ent"
	"clara/internal/db/ent/billingadjustment"
	"clara/internal/db/ent/billingsubscription"
	"clara/internal/db/ent/runtimesetting"
	"clara/internal/db/entstore"
	"entgo.io/ent/dialect"
)

const installationID = "clara"

type Service struct {
	DB       *entstore.Store
	Currency string
	Now      func() time.Time
}

type Overview struct {
	Currency     string           `json:"currency"`
	Balance      string           `json:"balance"`
	Subscription *Subscription    `json:"subscription,omitempty"`
	Windows      []WindowOverview `json:"windows,omitempty"`
}

type Subscription struct {
	ID              int64         `json:"id"`
	TierID          string        `json:"tier_id"`
	TierName        string        `json:"tier_name"`
	StartsAt        int64         `json:"starts_at"`
	EndsAt          int64         `json:"ends_at"`
	DefaultDuration time.Duration `json:"default_duration_ns"`
	Unlimited       bool          `json:"unlimited"`
	Active          bool          `json:"active"`
}

type WindowOverview struct {
	ID               string        `json:"id"`
	Name             string        `json:"name"`
	Amount           string        `json:"amount"`
	Used             string        `json:"used"`
	Remaining        string        `json:"remaining"`
	RemainingPercent float64       `json:"remaining_percent"`
	ResetsAt         int64         `json:"resets_at,omitempty"`
	Period           time.Duration `json:"period_ns"`
	NextPeriod       time.Duration `json:"next_period_ns"`
}

type AccountUpdate struct {
	IdempotencyKey string
	BalanceDelta   string
	Operation      string
	TierID         string
	Duration       time.Duration
}

func (s Service) timeNow() int64 {
	if s.Now != nil {
		return s.Now().UnixMilli()
	}
	return time.Now().UnixMilli()
}

func (s Service) EnsureCurrency(ctx context.Context) error {
	if s.Currency != "" && !currency.MatchString(s.Currency) {
		return ErrCurrency
	}
	return s.DB.Write(ctx, func(tx *ent.Tx) error {
		if err := s.DB.LockInstallation(ctx, tx); err != nil {
			return err
		}
		installation, err := tx.Installation.Get(ctx, installationID)
		if err != nil {
			return err
		}
		if installation.BillingCurrency == s.Currency {
			return nil
		}
		if installation.BillingCurrency != "" {
			return fmt.Errorf("%w (ledger currency: %s)", ErrCurrency, installation.BillingCurrency)
		}
		return tx.Installation.UpdateOneID(installationID).SetBillingCurrency(s.Currency).Exec(ctx)
	})
}

func (s Service) Overview(ctx context.Context, accountID string) (Overview, error) {
	var value Overview
	err := s.DB.Read(ctx, func(tx *ent.Tx) error {
		account, err := tx.Account.Get(ctx, accountID)
		if err != nil {
			return err
		}
		value, err = s.overview(ctx, tx, account, s.timeNow())
		return err
	})
	return value, err
}

func (s Service) overview(ctx context.Context, tx *ent.Tx, account *ent.Account, at int64) (Overview, error) {
	value := Overview{Currency: s.Currency, Balance: account.BillingBalance}
	sub, err := latestSubscription(ctx, tx, account.ID)
	if err != nil || sub == nil {
		return value, err
	}
	value.Subscription = &Subscription{
		ID: sub.ID, TierID: sub.TierID, TierName: sub.TierName,
		StartsAt: sub.StartsAt, EndsAt: sub.EndsAt, DefaultDuration: durationFromMillis(sub.DefaultDurationMs),
		Unlimited: sub.Unlimited, Active: isSubscriptionActive(sub, at),
	}
	if !value.Subscription.Active || sub.Unlimited {
		return value, nil
	}
	windows, err := currentWindows(ctx, tx, sub.ID)
	if err != nil {
		return Overview{}, err
	}
	for _, window := range windows {
		start, period := windowTime(window, at)
		used := window.Used
		if start != window.StartsAt {
			used = "0"
		}
		amount, available, err := amountsRemaining(window.Amount, used)
		if err != nil {
			return Overview{}, err
		}
		var percent float64
		if amount.Sign() > 0 {
			ratio := new(big.Rat).SetFrac(available, amount)
			percent, _ = ratio.Mul(ratio, big.NewRat(100, 1)).Float64()
		}
		resets := start + period
		if sub.EndsAt != noExpiration && resets >= sub.EndsAt {
			resets = 0
		}
		value.Windows = append(value.Windows, WindowOverview{
			ID: window.RuleID, Name: window.Name, Amount: window.Amount, Used: used,
			Remaining: FormatAmount(available), RemainingPercent: percent, ResetsAt: resets,
			Period: durationFromMillis(period), NextPeriod: durationFromMillis(window.NextPeriodMs),
		})
	}
	return value, nil
}

func (s Service) UpdateAccount(ctx context.Context, actor audit.Actor, accountID string, input AccountUpdate) (Overview, error) {
	if !currency.MatchString(s.Currency) {
		return Overview{}, ErrCurrency
	}
	delta, hash, err := normalizeUpdate(&input)
	if err != nil {
		return Overview{}, err
	}
	var result Overview
	err = s.DB.Write(ctx, func(tx *ent.Tx) error {
		settings, err := s.accountSettings(ctx, tx)
		if err != nil {
			return err
		}
		account, err := s.DB.LockAccount(ctx, tx, accountID)
		if err != nil {
			return err
		}
		at := s.timeNow()
		before, err := s.overview(ctx, tx, account, at)
		if err != nil {
			return err
		}
		old, err := tx.BillingAdjustment.Query().Where(
			billingadjustment.AccountIDEQ(accountID), billingadjustment.IdempotencyKeyEQ(input.IdempotencyKey),
		).Only(ctx)
		if err == nil {
			if old.InputHash != hash {
				return ErrConflict
			}
			result = before
			return nil
		}
		if !ent.IsNotFound(err) {
			return err
		}
		if err := updateSubscription(ctx, tx, accountID, settings, input, at); err != nil {
			return err
		}
		if delta != nil && delta.Sign() != 0 {
			balance, err := parseAmount(account.BillingBalance)
			if err != nil {
				return err
			}
			account, err = tx.Account.UpdateOneID(accountID).SetBillingBalance(FormatAmount(balance.Add(balance, delta))).Save(ctx)
			if err != nil {
				return err
			}
		}
		result, err = s.overview(ctx, tx, account, at)
		if err != nil {
			return err
		}
		deltaText := "0"
		if delta != nil {
			deltaText = input.BalanceDelta
		}
		if err := tx.BillingAdjustment.Create().SetAccountID(accountID).SetIdempotencyKey(input.IdempotencyKey).
			SetInputHash(hash).SetCurrency(s.Currency).SetBalanceDelta(deltaText).SetCreatedAt(at).Exec(ctx); err != nil {
			return err
		}
		return audit.Record(ctx, tx, actor, "account.billing.update", accountID, before, result, input)
	})
	return result, err
}

func (s Service) accountSettings(ctx context.Context, tx *ent.Tx) (Settings, error) {
	query := tx.RuntimeSetting.Query().Where(runtimesetting.IDEQ(1))
	if s.DB.Dialect() == dialect.Postgres {
		query.ForUpdate()
	}
	row, err := query.Only(ctx)
	if err != nil {
		return Settings{}, err
	}
	return DecodeSettings(row.Billing)
}

func normalizeUpdate(input *AccountUpdate) (*big.Int, string, error) {
	var delta *big.Int
	if input.BalanceDelta != "" {
		var err error
		delta, err = ParseAmount(strings.TrimSpace(input.BalanceDelta))
		if err != nil {
			return nil, "", apperror.Wrap(ErrInvalid, "billing_adjustment_invalid", "Invalid balance adjustment amount", nil)
		}
		input.BalanceDelta = FormatAmount(delta)
	}
	if !stableID.MatchString(input.IdempotencyKey) || input.Duration != 0 && !validDuration(input.Duration) {
		return nil, "", ErrInvalid
	}
	switch input.Operation {
	case "":
		if input.TierID != "" || input.Duration != 0 || delta == nil || delta.Sign() == 0 {
			return nil, "", ErrInvalid
		}
	case "open", "change":
		if !stableID.MatchString(input.TierID) {
			return nil, "", ErrInvalid
		}
	case "renew":
		if input.TierID != "" {
			return nil, "", ErrInvalid
		}
	case "end":
		if input.TierID != "" || input.Duration != 0 {
			return nil, "", ErrInvalid
		}
	default:
		return nil, "", ErrInvalid
	}
	raw, err := json.Marshal(input)
	if err != nil {
		return nil, "", err
	}
	hash := sha256.Sum256(raw)
	return delta, hex.EncodeToString(hash[:]), nil
}

func latestSubscription(ctx context.Context, tx *ent.Tx, accountID string) (*ent.BillingSubscription, error) {
	row, err := tx.BillingSubscription.Query().Where(billingsubscription.AccountIDEQ(accountID)).
		Order(ent.Desc(billingsubscription.FieldID)).First(ctx)
	if ent.IsNotFound(err) {
		return nil, nil
	}
	return row, err
}

func durationFromMillis(value int64) time.Duration { return time.Duration(value) * time.Millisecond }
