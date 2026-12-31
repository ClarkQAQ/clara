package billing

import (
	"context"
	"math/big"
	"strings"

	ent "clara/ent/cloud"
	pa "clara/ent/cloud/paymentapplication"
	"clara/internal/apipath"
	"clara/internal/apperror"
	"clara/internal/i18n"
	"clara/internal/selected/audit/cloud"
	"clara/internal/selected/billing/cloud/payment"
	store "clara/internal/store/cloud"
	"clara/pkg/util/httputil"
	"clara/pkg/util/id"
)

const NotifyPath = "/payments/" + payment.AlipayVibePay + "/notify"

var (
	ErrApplicationChanged = apperror.Wrap(ErrConflict, "payment_application_changed", "The payment application has changed", nil)
	ErrCredentials        = apperror.Wrap(ErrInvalid, "payment_credentials_invalid", "Invalid payment keys", nil)
	ErrPaymentAmount      = apperror.Wrap(ErrInvalid, "payment_amount_invalid", "Vibe Pay requires an exact amount between 0.01 and 100000000 CNY in whole cents", nil)
	ErrPaymentCurrency    = apperror.Wrap(ErrInvalid, "payment_currency_invalid", "Vibe Pay requires CNY", nil)
	ErrPaymentUnknown     = apperror.Wrap(ErrConflict, "payment_status_unknown", "Payment status is unconfirmed", nil)
)

type Application struct {
	ID, Provider, Name, AppID, SellerID   string
	Sandbox, Enabled, Current, Configured bool
	Revision                              int64
}

func application(v *ent.PaymentApplication) Application {
	return Application{ID: v.ID, Provider: v.Provider, Name: v.Name, AppID: v.AppID, SellerID: v.SellerID,
		Sandbox: v.Sandbox, Enabled: v.Enabled, Current: v.Current, Revision: v.Revision, Configured: len(v.PrivateKey) > 0 && len(v.PublicKey) > 0}
}

func (s Service) Applications(ctx context.Context) ([]Application, error) {
	rows, err := s.DB.PaymentApplication.Query().Order(ent.Asc(pa.FieldID)).All(ctx)
	if err != nil {
		return nil, err
	}
	result := make([]Application, 0, len(rows))
	for _, row := range rows {
		result = append(result, application(row))
	}
	return result, nil
}

func (s Service) PutApplication(ctx context.Context, actor audit.Actor, a Application, privateKey, publicKey string) (Application, error) {
	a.Name = strings.TrimSpace(a.Name)
	a.AppID = strings.TrimSpace(a.AppID)
	a.SellerID = strings.TrimSpace(a.SellerID)
	a.Current = a.Enabled && a.Current
	if a.Provider != payment.AlipayVibePay || a.Name == "" || a.AppID == "" || a.SellerID == "" {
		return Application{}, ErrInvalid
	}
	err := s.DB.Write(ctx, func(tx *ent.Tx) error {
		if err := s.DB.LockInstallation(ctx, tx); err != nil {
			return err
		}
		var before *Application
		var private, public []byte
		if a.ID == "" {
			if a.Revision != 0 {
				return ErrApplicationChanged
			}
			a.ID = id.New("payment")
		} else {
			row, err := tx.PaymentApplication.Get(ctx, a.ID)
			if ent.IsNotFound(err) {
				return ErrApplicationChanged
			}
			if err != nil {
				return err
			}
			if a.Revision != row.Revision {
				return ErrApplicationChanged
			}
			if a.Sandbox != row.Sandbox || a.Provider != row.Provider || a.AppID != row.AppID || a.SellerID != row.SellerID {
				return ErrInvalid
			}
			private, public = row.PrivateKey, row.PublicKey
			prev := application(row)
			before = &prev
		}
		var err error
		if key := strings.TrimSpace(privateKey); key != "" {
			private, err = s.Secrets.SealText("payment-private:"+a.ID, key)
			if err != nil {
				return err
			}
		}
		if key := strings.TrimSpace(publicKey); key != "" {
			public, err = s.Secrets.SealText("payment-public:"+a.ID, key)
			if err != nil {
				return err
			}
		}
		keys := &ent.PaymentApplication{ID: a.ID, AppID: a.AppID, SellerID: a.SellerID, Sandbox: a.Sandbox, PrivateKey: private, PublicKey: public}
		if _, err = s.processor(keys); err != nil {
			return ErrCredentials
		}
		if a.Current {
			if err := tx.PaymentApplication.Update().Where(pa.ProviderEQ(a.Provider), pa.CurrentEQ(true), pa.IDNEQ(a.ID)).
				SetCurrent(false).AddRevision(1).Exec(ctx); err != nil {
				return err
			}
		}
		a.Revision++
		a.Configured = true
		action := "payment_application.create"
		if before == nil {
			err = tx.PaymentApplication.Create().SetID(a.ID).SetProvider(a.Provider).SetName(a.Name).
				SetAppID(a.AppID).SetSellerID(a.SellerID).SetSandbox(a.Sandbox).SetCurrent(a.Current).SetEnabled(a.Enabled).
				SetRevision(a.Revision).SetPrivateKey(private).SetPublicKey(public).Exec(ctx)
		} else {
			action = "payment_application.update"
			err = tx.PaymentApplication.UpdateOneID(a.ID).SetName(a.Name).SetEnabled(a.Enabled).SetCurrent(a.Current).
				SetRevision(a.Revision).SetPrivateKey(private).SetPublicKey(public).Exec(ctx)
		}
		if err != nil {
			return err
		}
		return audit.Record(ctx, tx, actor, action, a.ID, before, a, nil)
	})
	return a, err
}

func (s Service) processor(app *ent.PaymentApplication) (payment.Provider, error) {
	private, err := s.Secrets.OpenText("payment-private:"+app.ID, app.PrivateKey)
	if err != nil {
		return nil, err
	}
	public, err := s.Secrets.OpenText("payment-public:"+app.ID, app.PublicKey)
	if err != nil {
		return nil, err
	}
	p, err := payment.NewVibePay(app.AppID, app.SellerID, app.Sandbox, private, public)
	if err != nil {
		return nil, err
	}
	if s.Now != nil {
		p.Now = s.Now
	}
	if s.HTTPClient != nil {
		p.Client = s.HTTPClient
	} else {
		p.Client = httputil.Client(s.Settings.Limits().HTTPTimeout)
	}
	return p, nil
}

func (s Service) originalProvider(ctx context.Context, o Order) (payment.Provider, error) {
	if o.Provider != payment.AlipayVibePay {
		return nil, ErrPayment
	}
	row, err := s.DB.PaymentApplication.Get(ctx, o.ApplicationID)
	if err != nil {
		return nil, err
	}
	return s.processor(row)
}

func (s Service) NotifyURL() string { return s.Origin + apipath.Prefix + NotifyPath }

type PaymentMethod struct {
	Provider          string
	Sandbox           bool
	UnavailableReason string
}

func (o Order) vibePayError(now int64) error {
	if o.Currency != "CNY" {
		return ErrPaymentCurrency
	}
	amount, err := ParseAmount(o.Due)
	if err != nil || amount.Sign() <= 0 {
		return ErrPaymentAmount
	}
	cents, remainder := new(big.Int).QuoRem(amount, cent, new(big.Int))
	if remainder.Sign() != 0 || cents.Cmp(big.NewInt(10_000_000_000)) > 0 {
		return ErrPaymentAmount
	}
	if o.ExpiresAt-now < payment.MinimumLifetime.Milliseconds() {
		return ErrQuote
	}
	return nil
}

func (s Service) paymentMethods(ctx context.Context, tx *ent.Tx, o *Order, now int64) (*ent.PaymentApplication, error) {
	if o.Due == "0" {
		return nil, nil
	}
	app, err := tx.PaymentApplication.Query().Where(pa.ProviderEQ(payment.AlipayVibePay), pa.CurrentEQ(true), pa.EnabledEQ(true)).Only(ctx)
	if err != nil && !ent.IsNotFound(err) {
		return nil, err
	}
	if app != nil {
		m := PaymentMethod{Provider: app.Provider, Sandbox: app.Sandbox}
		if detail, ok := apperror.Details(o.vibePayError(now)); ok {
			m.UnavailableReason = detail.Reason
		}
		o.Methods = append(o.Methods, m)
	}
	if s.Debug {
		o.Methods = append(o.Methods, PaymentMethod{Provider: payment.Debug})
	}
	return app, nil
}

func (s Service) checkoutLink(ctx context.Context, o Order, p payment.Provider) (Order, error) {
	if err := o.vibePayError(s.timeNow()); err != nil {
		return o, err
	}
	messages, err := store.AccountMessages(ctx, s.DB.AccountPreference, o.AccountID)
	if err != nil {
		return o, err
	}
	req := o.request()
	req.NotifyURL = s.NotifyURL()
	req.ReturnURL = s.Origin + "/settings/orders"
	subject := i18n.RechargeSubject
	if o.Kind == "subscription" {
		subject = i18n.SubscriptionSubject
	}
	req.Subject = messages.Text(subject)
	req.ExpiresAt = o.ExpiresAt
	res, err := p.Create(ctx, req)
	if err != nil {
		return o, ErrPayment
	}
	o.RedirectURL = res.RedirectURL
	return o, nil
}
