package billing

import (
	"context"
	"fmt"
	"math/big"

	"clara/internal/apperror"
	"clara/internal/db/ent"
	"clara/internal/db/ent/billingreservation"
	"clara/internal/db/ent/billingsubscription"
	"clara/internal/db/ent/billingwindow"
)

type Charge struct {
	Source        string
	QuotaAmount   string
	BalanceAmount string
}

type ChargeUsage struct {
	Kind       string
	ModelAlias string
	Quantity   int64
}

func (s Service) Reserve(ctx context.Context, tx *ent.Tx, catalog Settings, accountID string, requestID, startAt int64) error {
	if !currency.MatchString(s.Currency) {
		return ErrCurrency
	}
	account, err := s.DB.LockAccount(ctx, tx, accountID)
	if err != nil {
		return err
	}
	if account.Disabled {
		return ErrInsufficient
	}
	sub, err := tx.BillingSubscription.Query().Where(billingsubscription.AccountIDEQ(accountID), subscriptionActiveAt(startAt)).
		Order(ent.Desc(billingsubscription.FieldID)).First(ctx)
	if ent.IsNotFound(err) {
		err = nil
	} else if err != nil {
		return err
	}
	var windows []*ent.BillingWindow
	var unlimited bool
	if sub != nil {
		unlimited = sub.Unlimited
		if !unlimited {
			windows, err = windowsAt(ctx, tx, sub.ID, startAt)
		}
	} else if tier, ok := catalog.DefaultTier(); ok {
		unlimited = tier.Unlimited
		windows, err = defaultWindows(ctx, tx, account, tier, startAt, true)
	}
	if err != nil {
		return err
	}
	var windowIDs []int64
	for _, window := range windows {
		_, remaining, err := amountsRemaining(window.Amount, window.Used)
		if err != nil {
			return err
		}
		if remaining.Sign() == 0 {
			windowIDs = nil
			break
		}
		windowIDs = append(windowIDs, window.ID)
	}
	source := billingreservation.SourceSubscription
	if !unlimited && len(windowIDs) == 0 {
		source = billingreservation.SourceBalance
		balance, err := parseAmount(account.BillingBalance)
		if err != nil {
			return err
		}
		if balance.Sign() <= 0 {
			return ErrInsufficient
		}
	}
	return tx.BillingReservation.Create().SetID(requestID).SetAccountID(accountID).SetSource(source).
		SetWindowIds(windowIDs).Exec(ctx)
}

func (s Service) Settle(ctx context.Context, tx *ent.Tx, requestID int64, amount, currency, modelAlias string) (Charge, error) {
	return s.SettleUsage(ctx, tx, requestID, amount, currency, ChargeUsage{Kind: "model", ModelAlias: modelAlias})
}

func (s Service) SettleUsage(ctx context.Context, tx *ent.Tx, requestID int64, amount, currency string, usage ChargeUsage) (Charge, error) {
	reservation, err := tx.BillingReservation.Get(ctx, requestID)
	if ent.IsNotFound(err) {
		return Charge{}, nil
	}
	if err != nil {
		return Charge{}, err
	}
	if currency != s.Currency || currency == "" {
		return Charge{}, ErrCurrency
	}
	fee, err := ParseAmount(amount)
	if err != nil || fee.Sign() < 0 {
		return Charge{}, apperror.Wrap(ErrInvalid, "billing_charge_amount_invalid", "Invalid charge amount", nil)
	}
	account, err := s.DB.LockAccount(ctx, tx, reservation.AccountID)
	if ent.IsNotFound(err) {
		return Charge{}, nil
	}
	if err != nil {
		return Charge{}, err
	}
	deleted, err := tx.BillingReservation.Delete().Where(billingreservation.IDEQ(requestID)).Exec(ctx)
	if err != nil || deleted == 0 {
		return Charge{}, err
	}
	charge := Charge{Source: string(reservation.Source), QuotaAmount: "0", BalanceAmount: "0"}
	if reservation.Source == billingreservation.SourceBalance {
		if err := applyDelta(ctx, tx, account, new(big.Int).Neg(fee)); err != nil {
			return Charge{}, err
		}
		charge.BalanceAmount = FormatAmount(fee)
	} else {
		used, err := chargeQuota(ctx, tx, reservation.WindowIds, fee)
		if err != nil {
			return Charge{}, err
		}
		charge.QuotaAmount = FormatAmount(used)
	}
	if err := tx.BillingCharge.Create().SetID(requestID).SetAccountID(account.ID).SetSource(charge.Source).
		SetCurrency(currency).SetAmount(FormatAmount(fee)).SetQuotaAmount(charge.QuotaAmount).
		SetBalanceAmount(charge.BalanceAmount).SetKind(usage.Kind).SetQuantity(usage.Quantity).SetModelAlias(usage.ModelAlias).
		SetBalanceAfter(account.BillingBalance).SetCreatedAt(s.timeNow()).Exec(ctx); err != nil {
		return Charge{}, err
	}
	return charge, nil
}

func chargeQuota(ctx context.Context, tx *ent.Tx, windowIDs []int64, fee *big.Int) (*big.Int, error) {
	if len(windowIDs) == 0 || fee.Sign() == 0 {
		return fee, nil
	}
	windows, err := tx.BillingWindow.Query().Where(billingwindow.IDIn(windowIDs...)).All(ctx)
	if err != nil {
		return nil, err
	}
	if len(windows) != len(windowIDs) {
		return nil, fmt.Errorf("billing windows missing for settlement")
	}
	charge := new(big.Int).Set(fee)
	for _, window := range windows {
		_, remaining, err := amountsRemaining(window.Amount, window.Used)
		if err != nil {
			return nil, err
		}
		if remaining.Cmp(charge) < 0 {
			charge.Set(remaining)
		}
	}
	if charge.Sign() == 0 {
		return charge, nil
	}
	for _, window := range windows {
		used, err := ParseAmount(window.Used)
		if err != nil {
			return nil, err
		}
		if err := tx.BillingWindow.UpdateOneID(window.ID).SetUsed(FormatAmount(used.Add(used, charge))).Exec(ctx); err != nil {
			return nil, err
		}
	}
	return charge, nil
}

func (s Service) Release(ctx context.Context, tx *ent.Tx, requestID int64) error {
	_, err := tx.BillingReservation.Delete().Where(billingreservation.IDEQ(requestID)).Exec(ctx)
	return err
}

func (s Service) ReleaseAll(ctx context.Context, tx *ent.Tx) error {
	_, err := tx.BillingReservation.Delete().Exec(ctx)
	return err
}
