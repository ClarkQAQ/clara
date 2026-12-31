package billing

import (
	"context"
	"errors"
	"math/big"
	"strconv"

	ent "clara/ent/cloud"
	bo "clara/ent/cloud/billingorder"
	"clara/internal/selected/billing/cloud/payment"
)

var cent = new(big.Int).Exp(big.NewInt(10), big.NewInt(amountPrecision-2), nil)

func splitRefund(amount string) (string, string, error) {
	n, err := ParseAmount(amount)
	if err != nil || n.Sign() < 0 {
		return "", "", ErrInvalid
	}
	fraction := new(big.Int).Mod(n, cent)
	return FormatAmount(n.Sub(n, fraction)), FormatAmount(fraction), nil
}

func (o *Order) updateRefundState() {
	o.RefundState = o.Refunds[0].State
	for _, part := range o.Refunds {
		if part.State == payment.Pending {
			o.RefundState = payment.Pending
			return
		}
		if part.State != o.RefundState {
			o.RefundState = "mixed"
		}
	}
}

func (s Service) finishRefunds(ctx context.Context, o Order) (Order, error) {
	if o.RefundState != payment.Pending {
		return o, nil
	}
	var firstError error
	for i := range o.Refunds {
		if o.Refunds[i].State != payment.Pending {
			continue
		}
		err := s.refundPart(ctx, &o, i)
		// The order and the attempt are durable. A missing gateway response
		// leaves the refund visible as pending without undoing the purchase.
		if err != nil && !errors.Is(err, ErrPaymentUnknown) && firstError == nil {
			firstError = err
		}
	}
	return o, firstError
}

func (s Service) refundPart(ctx context.Context, o *Order, i int) error {
	part := o.Refunds[i]
	key := o.Number + "_" + strconv.Itoa(i)
	sourceRow, err := s.DB.BillingOrder.Query().Where(bo.NumberEQ(part.PaymentID), bo.AccountIDEQ(o.AccountID)).Only(ctx)
	if err != nil {
		return err
	}
	source, err := readOrder(sourceRow)
	if err != nil {
		return err
	}
	r := payment.Refund{ID: key, PaymentID: source.Number, Currency: o.Currency, Amount: part.Amount}
	if source.Provider == payment.Debug {
		if !s.Debug {
			return nil
		}
		pref, err := s.Preferences(ctx, o.AccountID)
		if err != nil {
			return err
		}
		result, err := (payment.Simulator{RefundOutcome: pref.DebugRefund}).Refund(ctx, r)
		if err != nil {
			return err
		}
		return s.recordRefund(ctx, o, i, r, result)
	}
	r.Amount, _, err = splitRefund(part.Amount)
	if err != nil {
		return err
	}
	if r.Amount == "0" {
		_, err := s.reserveRefund(ctx, o, i, r, sourceRow.ID, part.AttemptedAt)
		return err
	}
	processor, err := s.originalProvider(ctx, source)
	if err != nil {
		return err
	}
	if part.AttemptedAt != 0 {
		if s.timeNow()-part.AttemptedAt < payment.RefundQueryDelay.Milliseconds() {
			return nil
		}
		result, err := processor.QueryRefund(ctx, r)
		if err != nil {
			return ErrPaymentUnknown
		}
		if result.State != payment.Missing {
			if result.Transaction != source.Transaction || !matchingAmount(result.Amount, r.Amount) {
				return ErrPaymentUnknown
			}
			return s.recordRefund(ctx, o, i, r, result)
		}
	}
	send, err := s.reserveRefund(ctx, o, i, r, sourceRow.ID, part.AttemptedAt)
	if err != nil || !send {
		return err
	}
	result, err := processor.Refund(ctx, r)
	if err != nil {
		return ErrPaymentUnknown
	}
	if result.Transaction != "" && result.Transaction != source.Transaction {
		return ErrPaymentUnknown
	}
	return s.recordRefund(ctx, o, i, r, result)
}

// Reserve an attempt on both the refund and its original transaction. Persist
// fractional credit in the same transaction, before making the network call.
func (s Service) reserveRefund(ctx context.Context, o *Order, i int, r payment.Refund, sourceID, attemptedAt int64) (bool, error) {
	send := false
	err := s.editRefund(ctx, o, i, func(tx *ent.Tx, owner *ent.Account, row *ent.BillingOrder, part *Allocation) error {
		if part.AttemptedAt != attemptedAt {
			return nil
		}
		now := s.timeNow()
		if part.BalanceAmount == "" {
			_, fraction, err := splitRefund(part.Amount)
			if err != nil {
				return err
			}
			part.BalanceAmount, part.OriginalAmount = fraction, r.Amount
			if fraction != "0" {
				if err := credit(ctx, tx, owner, "refund", r.ID+"_fraction", fraction, o.Currency, now); err != nil {
					return err
				}
			}
			if r.Amount == "0" {
				part.State = "balance"
				return nil
			}
		}
		source := o
		if row.ID != sourceID {
			original, err := tx.BillingOrder.Get(ctx, sourceID)
			if err != nil {
				return err
			}
			value, err := readOrder(original)
			if err != nil {
				return err
			}
			source = &value
			row = original
		}
		if source.LastRefundAt != 0 && now-source.LastRefundAt < payment.RefundInterval.Milliseconds() {
			return nil
		}
		part.AttemptedAt, source.LastRefundAt = now, now
		send = true
		if source != o {
			return saveOrder(ctx, tx, row, *source, row.SubscriptionID)
		}
		return nil
	})
	return send, err
}

func (s Service) recordRefund(ctx context.Context, o *Order, i int, r payment.Refund, result payment.Result) error {
	if result.State != payment.Succeeded && result.State != payment.Failed {
		return nil
	}
	return s.editRefund(ctx, o, i, func(tx *ent.Tx, owner *ent.Account, _ *ent.BillingOrder, part *Allocation) error {
		if result.State == payment.Failed {
			if err := credit(ctx, tx, owner, "refund", r.ID, r.Amount, o.Currency, s.timeNow()); err != nil {
				return err
			}
			part.State, part.BalanceAmount, part.OriginalAmount = "balance", part.Amount, "0"
		} else {
			part.State, part.OriginalAmount = payment.Succeeded, r.Amount
			if part.BalanceAmount == "" {
				part.BalanceAmount = "0"
			}
			if part.BalanceAmount != "0" {
				part.State = "mixed"
			}
		}
		return nil
	})
}

func (s Service) editRefund(ctx context.Context, o *Order, i int, edit func(*ent.Tx, *ent.Account, *ent.BillingOrder, *Allocation) error) error {
	return s.DB.Write(ctx, func(tx *ent.Tx) error {
		owner, err := s.DB.LockAccount(ctx, tx, o.AccountID)
		if err != nil {
			return err
		}
		row, err := tx.BillingOrder.Query().Where(bo.NumberEQ(o.Number)).Only(ctx)
		if err != nil {
			return err
		}
		value, err := readOrder(row)
		if err != nil {
			return err
		}
		*o = value
		if o.Refunds[i].State != payment.Pending {
			return nil
		}
		if err := edit(tx, owner, row, &o.Refunds[i]); err != nil {
			return err
		}
		o.updateRefundState()
		return saveOrder(ctx, tx, row, *o, row.SubscriptionID)
	})
}
