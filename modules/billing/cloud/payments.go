package billing

import (
	"context"
	"net/http"

	ent "clara/ent/cloud"
	bo "clara/ent/cloud/billingorder"
	"clara/internal/selected/billing/cloud/payment"
)

func matchingAmount(actual, expected string) bool {
	n, err := ParseAmount(actual)
	return err == nil && FormatAmount(n) == expected
}

func (s Service) NotifyPayment(req *http.Request) (Order, error) {
	if err := req.ParseForm(); err != nil {
		return Order{}, err
	}
	ctx := req.Context()
	row, err := s.DB.BillingOrder.Query().Where(bo.NumberEQ(req.PostForm.Get("out_trade_no"))).Only(ctx)
	if err != nil {
		return Order{}, err
	}
	o, err := readOrder(row)
	if err != nil {
		return o, err
	}
	p, err := s.originalProvider(ctx, o)
	if err != nil {
		return o, err
	}
	result, err := p.Notification(req)
	if err != nil {
		return o, err
	}
	if result.ID != o.Number || !matchingAmount(result.Amount, o.Due) || o.Transaction != "" && o.Transaction != result.Transaction {
		return o, payment.ErrResponse
	}
	// Refund callbacks can carry TRADE_SUCCESS. Individual refund requests are
	// settled only from the refund API or the corresponding refund query.
	if result.Refunded && result.State != payment.Canceled || result.State == payment.Pending {
		return o, nil
	}
	return s.settlePayment(ctx, o.AccountID, o.Provider, result)
}

func (s Service) ManagePayment(ctx context.Context, account, number, action string) (Order, error) {
	if action != "continue" && action != "cancel" && action != "refresh" {
		return Order{}, ErrInvalid
	}
	row, err := s.DB.BillingOrder.Query().Where(bo.AccountIDEQ(account), bo.NumberEQ(number)).Only(ctx)
	if ent.IsNotFound(err) {
		return Order{}, ErrInvalid
	}
	if err != nil {
		return Order{}, err
	}
	o, err := readOrder(row)
	if err != nil {
		return o, err
	}
	if action == "refresh" && o.RefundState != "" {
		return s.finishRefunds(ctx, o)
	}
	if o.Provider != payment.AlipayVibePay {
		return o, ErrPayment
	}
	if !o.unpaid() {
		return o, nil
	}
	if action == "cancel" || action == "continue" && o.ExpiresAt-s.timeNow() < payment.MinimumLifetime.Milliseconds() {
		// An unopened page-pay URL is still spendable even when query returns
		// TRADE_NOT_EXIST. Keep trying to close it until expiry or confirmation.
		err = s.DB.Write(ctx, func(tx *ent.Tx) error {
			if _, err := s.DB.LockAccount(ctx, tx, account); err != nil {
				return err
			}
			row, err := tx.BillingOrder.Get(ctx, row.ID)
			if err != nil {
				return err
			}
			o, err = readOrder(row)
			if err != nil || !o.unpaid() || o.CancelRequested {
				return err
			}
			o.CancelRequested = true
			return saveOrder(ctx, tx, row, o, row.SubscriptionID)
		})
		if err != nil || !o.unpaid() {
			return o, err
		}
	}
	return s.checkPayment(ctx, o, action == "continue")
}

func (s Service) checkPayment(ctx context.Context, o Order, resume bool) (Order, error) {
	p, err := s.originalProvider(ctx, o)
	if err != nil {
		return o, err
	}
	// A missing-trade response is final only if the query itself was sent
	// after the page-pay link expired.
	expired := s.timeNow() >= o.ExpiresAt
	result, err := p.Query(ctx, o.Number)
	if err != nil {
		return o, ErrPaymentUnknown
	}
	if result.State != payment.Missing && !matchingAmount(result.Amount, o.Due) {
		return o, payment.ErrResponse
	}
	if result.State == payment.Pending && (o.CancelRequested || expired) {
		closed, err := p.Cancel(ctx, o.Number)
		if err != nil {
			// Payment can win the race against close, including a lost close response.
			closed, err = p.Query(ctx, o.Number)
			if err != nil || closed.State == payment.Missing || !matchingAmount(closed.Amount, o.Due) {
				return o, ErrPaymentUnknown
			}
		}
		if closed.Transaction != "" && result.Transaction != closed.Transaction {
			return o, payment.ErrResponse
		}
		result = closed
	}
	if result.State == payment.Missing && expired {
		result.State = payment.Expired
	}
	if result.State == payment.Missing || result.State == payment.Pending {
		if !resume {
			return o, nil
		}
		// A notification or cancellation may have completed while querying.
		row, err := s.DB.BillingOrder.Query().Where(bo.NumberEQ(o.Number)).Only(ctx)
		if err != nil {
			return o, err
		}
		o, err = readOrder(row)
		if err != nil {
			return o, err
		}
		if o.unpaid() && !o.CancelRequested && !expired {
			return s.checkoutLink(ctx, o, p)
		}
		return o, nil
	}
	return s.settlePayment(ctx, o.AccountID, o.Provider, result)
}
