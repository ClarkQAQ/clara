package billing

import (
	"context"
	"strconv"

	"clara/internal/billing/payment"
	"clara/internal/db/ent"
	bo "clara/internal/db/ent/billingorder"
)

// A refund remains pending until its processor reports a terminal result.
// A retry reuses the same per-source request ID, including after a restart.
func (s Service) finishRefunds(ctx context.Context, o Order) (Order, error) {
	if o.RefundState != payment.Pending || !s.Debug {
		return o, nil
	}
	pref, err := s.Preferences(ctx, o.AccountID)
	if err != nil {
		return o, err
	}
	processor := s.provider("", pref.DebugRefund)
	for i, part := range o.Refunds {
		if part.State != payment.Pending {
			continue
		}
		key := o.Number + "_" + strconv.Itoa(i)
		result, err := processor.Refund(ctx, payment.Refund{ID: key, PaymentID: part.PaymentID, Currency: o.Currency, Amount: part.Amount})
		if err != nil {
			return o, err
		}
		if result.State != payment.Succeeded && result.State != payment.Failed {
			continue
		}
		err = s.DB.Write(ctx, func(tx *ent.Tx) error {
			owner, err := s.DB.LockAccount(ctx, tx, o.AccountID)
			if err != nil {
				return err
			}
			row, err := tx.BillingOrder.Query().Where(bo.NumberEQ(o.Number)).Only(ctx)
			if err != nil {
				return err
			}
			o, err = readOrder(row)
			if err != nil {
				return err
			}
			if o.Refunds[i].State != payment.Pending {
				return nil
			}
			o.Refunds[i].State = result.State
			if result.State == payment.Failed {
				if err := credit(ctx, tx, owner, "refund", key, part.Amount, o.Currency, s.timeNow()); err != nil {
					return err
				}
				o.Refunds[i].State = "balance"
			}
			o.RefundState = o.Refunds[0].State
			for _, item := range o.Refunds {
				if item.State == payment.Pending {
					o.RefundState = payment.Pending
					break
				}
				if item.State != o.RefundState {
					o.RefundState = "mixed"
				}
			}
			return saveOrder(ctx, tx, row, o, row.SubscriptionID)
		})
		if err != nil {
			return o, err
		}
	}
	return o, nil
}
