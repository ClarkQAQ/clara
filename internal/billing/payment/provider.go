// Package payment defines the boundary between Cloud orders and payment processors.
package payment

import (
	"context"
	"errors"
	"net/http"
)

const (
	WeChat        = "wechat"
	Alipay        = "alipay"
	AlipayVibePay = "alipay_vibe_pay"
	PayPal        = "paypal"
	Stripe        = "stripe"
	Debug         = "debug"

	Missing    = "missing"
	Pending    = "pending"
	Processing = "processing"
	Succeeded  = "succeeded"
	Failed     = "failed"
	Canceled   = "canceled"
	Expired    = "expired"
)

type Request struct {
	ID, AccountID, Currency, Amount string
	Automatic                       bool
	Subject, NotifyURL, ReturnURL   string
	ExpiresAt                       int64
}

type Result struct {
	ID, Transaction, State, RedirectURL, QRCode string
	Amount                                      string
	PaidAt                                      int64
	Refunded                                    bool
}

type Refund struct {
	ID, PaymentID, Currency, Amount string
}

// Implementations use the supplied order and refund IDs as idempotency keys.
// A transport error leaves the outcome unknown until reconciled.
type Provider interface {
	SupportsAutomatic() bool
	Create(context.Context, Request) (Result, error)
	Query(context.Context, string) (Result, error)
	Cancel(context.Context, string) (Result, error)
	Notification(*http.Request) (Result, error)
	Refund(context.Context, Refund) (Result, error)
	QueryRefund(context.Context, Refund) (Result, error)
}

// Simulator receives its test outcomes from the persisted order or profile.
type Simulator struct{ Outcome, RefundOutcome string }

var _ Provider = Simulator{}

func (Simulator) SupportsAutomatic() bool                                 { return true }
func (s Simulator) Create(ctx context.Context, r Request) (Result, error) { return s.Query(ctx, r.ID) }
func (s Simulator) Query(_ context.Context, id string) (Result, error) {
	state := s.Outcome
	if state == "" {
		state = Pending
	}
	return Result{ID: id, Transaction: id, State: state}, nil
}
func (Simulator) Cancel(_ context.Context, id string) (Result, error) {
	return Result{ID: id, State: Canceled}, nil
}
func (Simulator) Notification(*http.Request) (Result, error) {
	return Result{}, errors.New("simulated payments are resolved by the signed-in account")
}
func (s Simulator) Refund(_ context.Context, r Refund) (Result, error) {
	state := s.RefundOutcome
	if state == "" {
		state = Succeeded
	}
	return Result{ID: r.ID, Transaction: r.PaymentID, State: state}, nil
}

func (s Simulator) QueryRefund(ctx context.Context, r Refund) (Result, error) {
	return s.Refund(ctx, r)
}
