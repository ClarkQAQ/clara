package server

import (
	"bytes"
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"clara/ent/cloud/billingorder"
	"clara/ent/cloud/session"
	v1 "clara/internal/rpc/cloud/v1"
	"clara/internal/secret"
	audit "clara/internal/selected/audit/cloud"
	billing "clara/internal/selected/billing/cloud"
	"clara/internal/selected/billing/cloud/payment"
	"clara/internal/selected/cloud/cloud/endpoint"
	store "clara/internal/store/cloud"
	"clara/internal/testutil/postgresfixture"
	"connectrpc.com/connect"
)

type gatewayCall struct {
	method, app, order, refund, amount string
}

type signedGateway struct {
	merchant, alipay *rsa.PrivateKey
	reply            func(gatewayCall) (map[string]string, error)
}

func signature(key *rsa.PrivateKey, data []byte) string {
	digest := sha256.Sum256(data)
	sig, err := rsa.SignPKCS1v15(rand.Reader, key, crypto.SHA256, digest[:])
	if err != nil {
		panic(err)
	}
	return base64.StdEncoding.EncodeToString(sig)
}

func formSignature(key *rsa.PrivateKey, v url.Values, notify bool) string {
	var fields []string
	for k, values := range v {
		if k != "sign" && (!notify || k != "sign_type") && values[0] != "" {
			fields = append(fields, k+"="+values[0])
		}
	}
	slices.Sort(fields)
	return signature(key, []byte(strings.Join(fields, "&")))
}

func (g *signedGateway) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.Method != "POST" || r.ParseForm() != nil || r.PostForm.Get("sign") != formSignature(g.merchant, r.PostForm, false) {
		return nil, errors.New("bad request signature")
	}
	v := r.PostForm
	var biz map[string]string
	if err := json.Unmarshal([]byte(v.Get("biz_content")), &biz); err != nil {
		return nil, err
	}
	c := gatewayCall{v.Get("method"), v.Get("app_id"), biz["out_trade_no"], biz["out_request_no"], biz["refund_amount"]}
	if c.app == "app-a" && r.URL.Host != "openapi-sandbox.dl.alipaydev.com" || c.app == "app-b" && r.URL.Host != "openapi.alipay.com" {
		return nil, errors.New("wrong gateway")
	}
	fields, err := g.reply(c)
	if err != nil {
		return nil, err
	}
	if fields["code"] == "" {
		fields["code"] = "10000"
		fields["out_trade_no"] = c.order
		fields["trade_no"] = "trade-" + c.order
		if c.refund != "" {
			fields["out_request_no"] = c.refund
		}
	}
	data, _ := json.MarshalIndent(fields, "", "  ")
	sign := signature(g.alipay, data)
	if fields["tamper"] != "" {
		sign = "bad"
	}
	body := fmt.Sprintf(`{"%s_response":%s,"sign":"%s"}`, strings.ReplaceAll(c.method, ".", "_"), data, sign)
	return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))}, nil
}

type vibeFixture struct {
	checkoutFixture
	gateway *signedGateway
	now     time.Time
	app     *v1.PaymentApplication
}

func (f *vibeFixture) putApp(t *testing.T, name string, sandbox bool) *v1.PaymentApplication {
	t.Helper()
	public, err := x509.MarshalPKIXPublicKey(&f.gateway.alipay.PublicKey)
	if err != nil {
		t.Fatal(err)
	}
	private, err := x509.MarshalPKCS8PrivateKey(f.gateway.merchant)
	if err != nil {
		t.Fatal(err)
	}
	req := &v1.PutPaymentApplicationRequest{Application: &v1.PaymentApplication{Provider: payment.AlipayVibePay, Name: name, AppId: name, SellerId: "seller", Enabled: true, Current: true, Sandbox: sandbox},
		PrivateKey: string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: private})), PublicKey: base64.StdEncoding.EncodeToString(public)}
	if _, err := f.endpoints().PutPaymentApplication(t.Context(), preferenceRequest(req, f.buyer)); connect.CodeOf(err) != connect.CodePermissionDenied {
		t.Fatalf("non-admin: %v", err)
	}
	saved, err := f.endpoints().PutPaymentApplication(t.Context(), preferenceRequest(req, f.adminToken))
	if err != nil {
		t.Fatal(err)
	}
	app := saved.Msg.Application
	row, err := f.Auth.DB.PaymentApplication.Get(t.Context(), app.Id)
	if err != nil || !app.Configured || bytes.Contains(row.PrivateKey, private) || bytes.Contains(row.PublicKey, public) {
		t.Fatalf("configuration storage: %v", err)
	}
	return app
}

func setupVibe(t *testing.T, db *store.Store) *vibeFixture {
	t.Helper()
	key := func() *rsa.PrivateKey {
		k, err := rsa.GenerateKey(rand.Reader, 2048)
		if err != nil {
			t.Fatal(err)
		}
		return k
	}
	g := &signedGateway{merchant: key(), alipay: key(), reply: func(c gatewayCall) (map[string]string, error) {
		return nil, fmt.Errorf("unexpected request %v", c)
	}}
	f := &vibeFixture{checkoutFixture: setupCheckout(t, db), gateway: g, now: time.Now().Truncate(time.Second)}
	service := f.endpoints().BillingService()
	service.Debug = false
	service.Now = func() time.Time { return f.now }
	service.Origin = "https://clara.test"
	service.HTTPClient = &http.Client{Transport: g}
	var err error
	service.Secrets, err = secret.New(base64.StdEncoding.EncodeToString(make([]byte, 32)))
	if err != nil {
		t.Fatal(err)
	}
	f.Auth.Config.PaymentDebugEnabled = false
	f.Billing = &service
	f.app = f.putApp(t, "app-a", true)
	return f
}

func (f *vibeFixture) create(t *testing.T, p *v1.BillingPurchase, key string) *v1.CreateBillingOrderResponse {
	t.Helper()
	req := f.preview(t, p, key)
	if req.Provider != "" {
		req.Provider = payment.AlipayVibePay
	}
	ctx := context.WithValue(t.Context(), endpoint.WebOriginKey{}, f.Billing.Origin)
	result, err := f.endpoints().CreateBillingOrder(ctx, preferenceRequest(req, f.buyer))
	if err != nil {
		t.Fatal(err)
	}
	return result.Msg
}

func (f *vibeFixture) notify(t *testing.T, o *v1.BillingOrder, overrides map[string]string) *http.Request {
	t.Helper()
	form := url.Values{
		"app_id": {"app-a"}, "seller_id": {"seller"}, "trade_no": {"trade-" + o.Id}, "out_trade_no": {o.Id}, "total_amount": {o.Due + ".00"},
		"trade_status": {"TRADE_SUCCESS"}, "sign_type": {"RSA2"}, "subject": {"套餐 + 充值"}, "gmt_payment": {f.now.In(time.FixedZone("CST", 8*3600)).Format(time.DateTime)},
	}
	for k, v := range overrides {
		form.Set(k, v)
	}
	form.Set("sign", formSignature(f.gateway.alipay, form, true))
	if overrides["sign"] != "" {
		form.Set("sign", "invalid")
	}
	r := httptest.NewRequestWithContext(t.Context(), http.MethodPost, f.Billing.NotifyURL(), strings.NewReader(form.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	return r
}

func checkoutContent(t *testing.T, redirectURL string) map[string]string {
	t.Helper()
	link, err := url.Parse(redirectURL)
	if err != nil {
		t.Fatal(err)
	}
	var content map[string]string
	if err := json.Unmarshal([]byte(link.Query().Get("biz_content")), &content); err != nil {
		t.Fatal(err)
	}
	return content
}

func TestVibePayCheckout(t *testing.T) {
	forEachServerDatabase(t, func(t *testing.T, db *store.Store) {
		f := setupVibe(t, db)
		ctx := t.Context()
		a := f.app
		a.Name = "renamed"
		edit := preferenceRequest(&v1.PutPaymentApplicationRequest{Application: a}, f.adminToken)
		if _, err := f.endpoints().PutPaymentApplication(ctx, edit); err != nil {
			t.Fatal(err)
		}
		if _, err := f.endpoints().PutPaymentApplication(ctx, edit); err == nil {
			t.Fatal("stale revision")
		}
		if _, err := f.endpoints().ListPaymentApplications(ctx, preferenceRequest(&v1.ListPaymentApplicationsRequest{}, f.buyer)); err == nil {
			t.Fatal("buyer read applications")
		}
		p := &v1.BillingPurchase{TopupId: "bundle"}
		result := f.create(t, p, "bundle")
		o := result.Order
		link, err := url.Parse(result.RedirectUrl)
		if err != nil {
			t.Fatal(err)
		}
		q := link.Query()
		if link.Host != "openapi-sandbox.dl.alipaydev.com" || !o.Sandbox || o.PaymentApplicationId != "" || q.Get("method") != "alipay.trade.page.pay" ||
			q.Get("sign") != formSignature(f.gateway.merchant, q, false) || q.Get("notify_url") != f.Billing.NotifyURL() || q.Get("return_url") != "https://clara.test/settings/orders" {
			t.Fatalf("unexpected checkout %v", o)
		}
		biz := checkoutContent(t, result.RedirectUrl)
		if biz["subject"] != "Clara Cloud 充值" || biz["total_amount"] != "90" || biz["out_trade_no"] != o.Id || biz["product_code"] != "FAST_INSTANT_TRADE_PAY" || biz["time_expire"] == "" {
			t.Fatalf("biz %v", biz)
		}
		f.putApp(t, "app-b", false)
		f.gateway.reply = func(c gatewayCall) (map[string]string, error) {
			if c.app != "app-a" || c.order != o.Id || c.method != "alipay.trade.query" {
				return nil, fmt.Errorf("wrong application %v", c)
			}
			return map[string]string{"code": "40004", "sub_code": "ACQ.TRADE_NOT_EXIST"}, nil
		}
		if _, err := f.endpoints().UpdateLocale(ctx, preferenceRequest(&v1.UpdateLocaleRequest{Locale: "en"}, f.buyer)); err != nil {
			t.Fatal(err)
		}
		again := f.create(t, p, "bundle")
		if again.Order.Id != o.Id || !strings.Contains(again.RedirectUrl, "app_id=app-a") {
			t.Fatalf("rebound order: %v", again.Order)
		}
		if retry := checkoutContent(t, again.RedirectUrl); retry["subject"] != "Clara Cloud recharge" || retry["total_amount"] != "90" || retry["out_trade_no"] != o.Id {
			t.Fatalf("localized checkout retry: %v", retry)
		}
		req := &v1.ManageBillingPaymentRequest{Id: o.Id, Action: "refresh"}
		if _, err := f.endpoints().ManageBillingPayment(ctx, preferenceRequest(req, f.other)); err == nil {
			t.Fatal("cross-account checkout")
		}
		f.Billing.Debug = true
		if _, err := f.endpoints().ResolveDebugPayment(ctx, preferenceRequest(&v1.ResolveDebugPaymentRequest{Id: o.Id, Result: "succeeded"}, f.buyer)); err == nil {
			t.Fatal("simulated real payment")
		}
		f.Billing.Debug = false
		handler := f.Handler(f.Auth.Config)
		send := func(r *http.Request) bool {
			w := httptest.NewRecorder()
			handler.ServeHTTP(w, r)
			return w.Code == 200 && w.Body.String() == "success"
		}
		for _, bad := range []map[string]string{{"seller_id": "wrong"}, {"app_id": "app-b"}, {"total_amount": "100.00"}, {"sign": "bad"}, {"trade_no": ""}} {
			if send(f.notify(t, o, bad)) {
				t.Errorf("accepted %v", bad)
			}
		}
		if !send(f.notify(t, o, map[string]string{"gmt_refund": "2026-02-03 01:00:00", "refund_fee": "1.00"})) || f.overview(t).Balance != "0" {
			t.Fatal("refund notification granted credit")
		}
		paidAt := f.now.In(time.FixedZone("CST", 28800)).Format(time.DateTime)
		success := f.notify(t, o, nil)
		f.now = f.now.Add(20 * time.Minute)
		f.gateway.reply = func(c gatewayCall) (map[string]string, error) {
			return map[string]string{"trade_status": "TRADE_SUCCESS", "total_amount": "90.00", "send_pay_date": paidAt}, nil
		}
		var wg sync.WaitGroup
		wg.Go(func() {
			if !send(success) {
				t.Error("notification failed")
			}
		})
		wg.Go(func() {
			if err := f.Billing.Reconcile(ctx); err != nil {
				t.Error(err)
			}
		})
		wg.Wait()
		if !send(f.notify(t, o, nil)) || f.overview(t).Balance != "100" {
			t.Fatal("duplicate settlement")
		}
		if send(f.notify(t, o, map[string]string{"trade_no": "wrong"})) {
			t.Fatal("accepted wrong transaction")
		}
		if !send(f.notify(t, o, map[string]string{"trade_status": "TRADE_CLOSED", "gmt_payment": ""})) {
			t.Fatal("late close")
		}
		orders, err := f.endpoints().ListBillingOrders(ctx, preferenceRequest(&v1.ListBillingOrdersRequest{Admin: true, Id: o.Id}, f.adminToken))
		if err != nil {
			t.Fatal(err)
		}
		saved := orders.Msg.Orders[0]
		if saved.State != "succeeded" || saved.PaymentApplicationId != a.Id || saved.TransactionId != "trade-"+o.Id || saved.PaidAt != o.CreatedAt {
			t.Fatal(saved)
		}
	})
}

func TestVibePayAmounts(t *testing.T) {
	forEachServerDatabase(t, func(t *testing.T, db *store.Store) {
		f := setupVibe(t, db)
		ctx := t.Context()
		for _, amount := range []string{"0.01", "10.000", "100000000", "0.001", "10.005", "100000000.01", "100000001"} {
			ok := amount == "0.01" || amount == "10.000" || amount == "100000000"
			p := &v1.BillingPurchase{Amount: amount}
			q, err := f.endpoints().PreviewBillingOrder(ctx, preferenceRequest(&v1.PreviewBillingOrderRequest{Purchase: p}, f.buyer))
			if err != nil || len(q.Msg.Methods) != 1 || (q.Msg.Methods[0].UnavailableReason == "") != ok {
				t.Fatalf("preview %s: %v %v", amount, q, err)
			}
			req := &v1.CreateBillingOrderRequest{Purchase: p, Provider: payment.AlipayVibePay, Token: q.Msg.Token, IdempotencyKey: "test" + strings.ReplaceAll(amount, ".", "_")}
			_, err = f.endpoints().CreateBillingOrder(ctx, preferenceRequest(req, f.buyer))
			if (err == nil) != ok {
				t.Fatalf("%s: %v", amount, err)
			}
		}
		f.Billing.Currency = "USD"
		q, _, err := f.Billing.Preview(ctx, "unused", billing.Purchase{Amount: "1"})
		if err != nil || q.Methods[0].UnavailableReason != "payment_currency_invalid" {
			t.Fatalf("%v %v", q, err)
		}
		f.app.Enabled = false
		if _, err := f.endpoints().PutPaymentApplication(ctx, preferenceRequest(&v1.PutPaymentApplicationRequest{Application: f.app}, f.adminToken)); err != nil {
			t.Fatal(err)
		}
		q, _, err = f.Billing.Preview(ctx, "unused", billing.Purchase{Amount: "1"})
		if err != nil || len(q.Methods) != 0 {
			t.Fatalf("disabled methods: %v %v", q.Methods, err)
		}
	})
}

func (f *vibeFixture) load(t *testing.T, number string) billing.Order {
	t.Helper()
	rows, _, err := f.Billing.ListOrders(t.Context(), billing.OrderFilter{Number: number})
	if err != nil || len(rows) != 1 {
		t.Fatalf("load %s %v", number, err)
	}
	return rows[0]
}

func (f *vibeFixture) changeCatalog(t *testing.T, change func(*billing.Settings)) {
	t.Helper()
	c, err := f.Billing.Catalog(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	change(&c)
	if _, err := f.Billing.SaveCatalog(t.Context(), audit.Actor{}, c.Revision, c); err != nil {
		t.Fatal(err)
	}
}

func TestVibePayRefundRecovery(t *testing.T) {
	forEachServerDatabase(t, func(t *testing.T, db *store.Store) {
		f := setupVibe(t, db)
		ctx := t.Context()
		p := &v1.BillingPurchase{TopupId: "bundle"}
		lost := f.create(t, p, "lost").Order
		denied := f.create(t, p, "denied").Order
		f.changeCatalog(t, func(c *billing.Settings) { c.Topups[0].Price = "91" })
		f.putApp(t, "app-b", false)
		var calls []gatewayCall
		f.gateway.reply = func(c gatewayCall) (map[string]string, error) {
			if c.order == denied.Id && c.method == "alipay.trade.query" {
				return map[string]string{"code": "40004", "sub_code": "ACQ.TRADE_NOT_EXIST"}, nil
			}
			calls = append(calls, c)
			if c.app != "app-a" || c.refund != c.order+"_0" {
				t.Errorf("wrong routing: %v", c)
			}
			if c.method == "alipay.trade.fastpay.refund.query" {
				return map[string]string{"refund_status": "REFUND_SUCCESS", "refund_amount": "90.00"}, nil
			}
			if c.amount != "90" {
				t.Errorf("refund of credited value: %v", c)
			}
			if c.order == denied.Id {
				return map[string]string{"code": "40004", "sub_code": "ACQ.TRADE_HAS_FINISHED"}, nil
			}
			return nil, io.ErrUnexpectedEOF
		}
		if _, err := f.Billing.NotifyPayment(f.notify(t, lost, nil)); err != nil {
			t.Fatal(err)
		}
		o := f.load(t, lost.Id)
		if o.RefundState != "pending" || o.State != "expired" || o.Refund != "90" || f.overview(t).Balance != "0" {
			t.Fatalf("lost response: %+v", o)
		}
		if err := f.Billing.Reconcile(ctx); err != nil || len(calls) != 1 {
			t.Fatalf("early retry %v %v", calls, err)
		}
		restarted := *f.Billing
		f.now = f.now.Add(11 * time.Second)
		if err := restarted.Reconcile(ctx); err != nil {
			t.Fatal(err)
		}
		if f.load(t, lost.Id).RefundState != "succeeded" || len(calls) != 2 || f.overview(t).Balance != "0" {
			t.Fatalf("recovery %v", calls)
		}
		for range 2 {
			o, err := f.Billing.NotifyPayment(f.notify(t, denied, nil))
			if err != nil || o.RefundState != "balance" || o.Refunds[0].BalanceAmount != "90" {
				t.Fatalf("%v %v", o, err)
			}
		}
		if len(calls) != 3 || f.overview(t).Balance != "90" {
			t.Fatalf("fallback %v", calls)
		}
	})
}

func TestVibePayMultipleSources(t *testing.T) {
	forEachServerDatabase(t, func(t *testing.T, db *store.Store) {
		f := setupVibe(t, db)
		ctx := t.Context()
		f.changeCatalog(t, func(c *billing.Settings) {
			for i, price := range []string{"17.995", "17.99", "7.985"} {
				id := fmt.Sprintf("basic%d", i)
				c.Plans = append(c.Plans, billing.Plan{ID: id, Name: id, Term: "monthly", Published: true})
				c.Tiers = append(c.Tiers, billing.Tier{ID: id, PlanID: id, Price: price, Unlimited: true})
			}
		})
		sub := func(id string) *v1.BillingPurchase { return &v1.BillingPurchase{TierId: id, OfferId: id} }
		first := f.create(t, sub("pro"), "open").Order
		if _, err := f.Billing.NotifyPayment(f.notify(t, first, nil)); err != nil {
			t.Fatal(err)
		}
		f.putApp(t, "app-b", false)
		renewal := f.create(t, sub("pro"), "renew")
		if renewal.Order.Operation != "renew" || !strings.HasPrefix(renewal.RedirectUrl, "https://openapi.alipay.com/") {
			t.Fatal(renewal.Order)
		}
		if _, err := f.Billing.NotifyPayment(f.notify(t, renewal.Order, map[string]string{"app_id": "app-b"})); err != nil {
			t.Fatal(err)
		}
		var calls []gatewayCall
		f.gateway.reply = func(c gatewayCall) (map[string]string, error) {
			calls = append(calls, c)
			if c.order == first.Id && c.app != "app-a" || c.order == renewal.Order.Id && c.app != "app-b" {
				t.Errorf("source %v", c)
			}
			if c.order == renewal.Order.Id {
				return map[string]string{"fund_change": "Y"}, nil
			}
			if c.method == "alipay.trade.fastpay.refund.query" {
				return map[string]string{}, nil
			}
			if len(calls) == 1 {
				return map[string]string{"fund_change": "N"}, nil
			}
			return map[string]string{"code": "40004", "sub_code": "ACQ.TRADE_NOT_ALLOW_REFUND"}, nil
		}
		mixed := f.create(t, sub("basic0"), "change").Order
		if mixed.Refund != "38.005" || mixed.Due != "0" || mixed.RefundState != "pending" || len(calls) != 2 || calls[0].amount != "10" || calls[1].amount != "28" || f.overview(t).Balance != "0.005" {
			t.Fatalf("multi-source %v %v", mixed, calls)
		}
		fractional := f.create(t, sub("basic1"), "fraction").Order
		if fractional.Refund != "0.005" || fractional.RefundState != "balance" || len(calls) != 2 || f.overview(t).Balance != "0.01" {
			t.Fatalf("fractional %v %v", fractional, calls)
		}
		next := f.create(t, sub("basic2"), "second").Order
		if next.RefundState != "pending" || len(calls) != 2 || f.overview(t).Balance != "0.015" {
			t.Fatalf("cooldown %v %v", next, calls)
		}
		f.now = f.now.Add(3 * time.Second)
		if err := f.Billing.Reconcile(ctx); err != nil || len(calls) != 3 || f.overview(t).Balance != "10.015" {
			t.Fatalf("after cooldown: %v %v", calls, err)
		}
		f.now = f.now.Add(8 * time.Second)
		for range 2 {
			if err := f.Billing.Reconcile(ctx); err != nil {
				t.Fatal(err)
			}
		}
		if len(calls) != 5 || calls[0] != calls[4] || f.overview(t).Balance != "20.015" {
			t.Fatalf("request id %v", calls)
		}
		item := f.load(t, mixed.Id)
		if item.RefundState != "mixed" || item.Refunds[0].BalanceAmount != "10.005" || item.Refunds[1].OriginalAmount != "28" {
			t.Fatal(item.Refunds)
		}
	})
}

func TestVibePayDeleteWhileUnsettled(t *testing.T) {
	forEachServerDatabase(t, func(t *testing.T, db *store.Store) {
		f := setupVibe(t, db)
		ctx := t.Context()
		o := f.create(t, &v1.BillingPurchase{Amount: "7"}, "delete").Order
		if err := db.Session.Update().Where(session.AccountIDEQ(o.AccountId)).SetSecurityVerifiedAt(time.Now().UnixMilli()).Exec(ctx); err != nil {
			t.Fatal(err)
		}
		own := func() error {
			_, err := f.endpoints().DeleteOwnAccount(ctx, preferenceRequest(&v1.DeleteOwnAccountRequest{}, f.buyer))
			return err
		}
		admin := func() error {
			_, err := f.endpoints().DeleteAccount(ctx, preferenceRequest(&v1.DeleteAccountRequest{Id: o.AccountId}, f.adminToken))
			return err
		}
		f.gateway.reply = func(c gatewayCall) (map[string]string, error) { return nil, context.DeadlineExceeded }
		requireErrorDetail(t, own(), "billing_payments_pending")
		f.gateway.reply = func(c gatewayCall) (map[string]string, error) {
			return map[string]string{"code": "40004", "sub_code": "ACQ.TRADE_NOT_EXIST"}, nil
		}
		requireErrorDetail(t, admin(), "billing_payments_pending")
		if !f.load(t, o.Id).CancelRequested {
			t.Fatal("lost cancellation")
		}
		var newer *v1.BillingOrder
		f.gateway.reply = func(c gatewayCall) (map[string]string, error) {
			if c.method == "alipay.trade.query" {
				newer = f.create(t, &v1.BillingPurchase{Amount: "3"}, "concurrent").Order
				return map[string]string{"trade_status": "WAIT_BUYER_PAY", "total_amount": "7.00"}, nil
			}
			return map[string]string{}, nil
		}
		requireErrorDetail(t, own(), "billing_payments_pending")
		if f.load(t, o.Id).State != "canceled" || newer == nil {
			t.Fatal("not closed")
		}
		f.now = f.now.Add(16 * time.Minute)
		f.gateway.reply = func(c gatewayCall) (map[string]string, error) {
			return map[string]string{"code": "40004", "sub_code": "ACQ.TRADE_NOT_EXIST"}, nil
		}
		if err := admin(); err != nil {
			t.Fatal(err)
		}
		if db.BillingOrder.Query().Where(billingorder.AccountIDEQ(o.AccountId)).ExistX(ctx) {
			t.Fatal("orders retained")
		}
	})
}

func TestVibePayCloseRaceAndDeletion(t *testing.T) {
	forEachServerDatabase(t, func(t *testing.T, db *store.Store) {
		f := setupVibe(t, db)
		ctx := t.Context()
		o := f.create(t, &v1.BillingPurchase{TopupId: "bundle"}, "race").Order
		if err := db.Session.Update().Where(session.AccountIDEQ(o.AccountId)).SetSecurityVerifiedAt(time.Now().UnixMilli()).Exec(ctx); err != nil {
			t.Fatal(err)
		}
		closed := false
		f.gateway.reply = func(c gatewayCall) (map[string]string, error) {
			if c.method == "alipay.trade.close" {
				closed = true
				return nil, context.DeadlineExceeded
			}
			if closed {
				return map[string]string{"trade_status": "TRADE_SUCCESS", "total_amount": "90"}, nil
			}
			return map[string]string{"trade_status": "WAIT_BUYER_PAY", "total_amount": "90"}, nil
		}
		updated, err := f.Billing.ManagePayment(ctx, o.AccountId, o.Id, "cancel")
		if err != nil || updated.State != "succeeded" || f.overview(t).Balance != "100" {
			t.Fatalf("race %v %v", updated, err)
		}
		if _, err := f.Billing.NotifyPayment(f.notify(t, o, nil)); err != nil || f.overview(t).Balance != "100" {
			t.Fatal("late callback", err)
		}
		second := f.create(t, &v1.BillingPurchase{Amount: "5"}, "late").Order
		f.now = f.now.Add(16 * time.Minute)
		f.gateway.reply = func(c gatewayCall) (map[string]string, error) {
			if c.method == "alipay.trade.refund" {
				return map[string]string{}, nil
			}
			return map[string]string{"refund_status": "REFUND_SUCCESS", "refund_amount": "5.00"}, nil
		}
		if _, err := f.Billing.NotifyPayment(f.notify(t, second, nil)); err != nil {
			t.Fatal(err)
		}
		_, err = f.endpoints().DeleteOwnAccount(ctx, preferenceRequest(&v1.DeleteOwnAccountRequest{}, f.buyer))
		requireErrorDetail(t, err, "billing_payments_pending")
		f.now = f.now.Add(11 * time.Second)
		if _, err = f.endpoints().DeleteOwnAccount(ctx, preferenceRequest(&v1.DeleteOwnAccountRequest{}, f.buyer)); err != nil {
			t.Fatal(err)
		}
	})
}

func TestVibePayBatchesAfterRestart(t *testing.T) {
	t.Run("SQLite", func(t *testing.T) { checkVibeRestart(t, "") })
	t.Run("PostgreSQL", func(t *testing.T) { checkVibeRestart(t, postgresfixture.DSN(t)) })
}

func checkVibeRestart(t *testing.T, dsn string) {
	ctx := t.Context()
	cfg := store.Config{DataRoot: t.TempDir(), DatabaseURL: dsn}
	db, err := store.Initialize(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	f := setupVibe(t, db)
	first := f.create(t, &v1.BillingPurchase{Amount: "1"}, "first").Order
	for n := 1; n < 101; n++ {
		p := billing.Purchase{Amount: "1"}
		_, token, err := f.Billing.Preview(ctx, first.AccountId, p)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = f.Billing.Place(ctx, first.AccountId, p, token, fmt.Sprintf("purchase%d", n), payment.AlipayVibePay); err != nil {
			t.Fatal(err)
		}
	}
	f.putApp(t, "app-b", false)
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := store.Initialize(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	db = reopened
	service := billing.Service{DB: db, Currency: "CNY", Secrets: f.Billing.Secrets, Now: f.Billing.Now, HTTPClient: f.Billing.HTTPClient}
	corrupt := true
	f.gateway.reply = func(c gatewayCall) (map[string]string, error) {
		if c.app != "app-a" {
			t.Errorf("wrong app: %v", c)
		}
		fields := map[string]string{"trade_status": "TRADE_SUCCESS", "total_amount": "1.00"}
		if corrupt && c.order == first.Id {
			fields["tamper"] = "1"
		}
		return fields, nil
	}
	if err := service.Reconcile(ctx); !errors.Is(err, billing.ErrPaymentUnknown) {
		t.Fatal("bad signature", err)
	}
	if balance := db.Account.GetX(ctx, first.AccountId).BillingBalance; balance != "100" {
		t.Fatalf("first sweep: %s", balance)
	}
	corrupt = false
	for range 2 {
		if err := service.Reconcile(ctx); err != nil {
			t.Fatal(err)
		}
	}
	if balance := db.Account.GetX(ctx, first.AccountId).BillingBalance; balance != "101" {
		t.Fatalf("recovery: %s", balance)
	}
}

func TestVibePaySwitchDuringCheckout(t *testing.T) {
	forEachServerDatabase(t, func(t *testing.T, db *store.Store) {
		f := setupVibe(t, db)
		p := &v1.BillingPurchase{Amount: "100"}
		req := f.preview(t, p, "stale")
		req.Provider = payment.AlipayVibePay
		f.putApp(t, "app-b", false)
		if _, err := f.endpoints().CreateBillingOrder(t.Context(), preferenceRequest(req, f.buyer)); err == nil {
			t.Fatal("accepted sandbox preview in production")
		}
		ctx := t.Context()
		apps, err := f.Billing.Applications(ctx)
		if err != nil {
			t.Fatal(err)
		}
		var wg sync.WaitGroup
		for _, app := range apps {
			wg.Go(func() {
				app.Current = true
				if _, err := f.Billing.PutApplication(ctx, audit.Actor{}, app, "", ""); err != nil && !errors.Is(err, billing.ErrApplicationChanged) {
					t.Error(err)
				}
			})
		}
		wg.Wait()
		apps, err = f.Billing.Applications(ctx)
		if err != nil || apps[0].Current == apps[1].Current {
			t.Fatalf("current: %v %v", apps, err)
		}
		result := f.create(t, p, "valid")
		for _, app := range apps {
			if app.Current && (!strings.Contains(result.RedirectUrl, "app_id="+app.AppID) || f.load(t, result.Order.Id).ApplicationID != app.ID) {
				t.Fatal("order binding")
			}
		}
	})
}

func TestVibePayUpgradeAndRedeem(t *testing.T) {
	forEachServerDatabase(t, func(t *testing.T, db *store.Store) {
		f := setupVibe(t, db)
		f.changeCatalog(t, func(c *billing.Settings) {
			c.Plans = append(c.Plans, billing.Plan{ID: "plus", Name: "Plus", Term: "monthly", Published: true})
			c.Tiers = append(c.Tiers, billing.Tier{ID: "plus", PlanID: "plus", Price: "48", Unlimited: true})
		})
		first := f.create(t, &v1.BillingPurchase{TierId: "pro", OfferId: "pro"}, "start").Order
		if _, err := f.Billing.NotifyPayment(f.notify(t, first, nil)); err != nil {
			t.Fatal(err)
		}
		upgrade := f.create(t, &v1.BillingPurchase{TierId: "plus", OfferId: "plus"}, "upgrade")
		if upgrade.Order.Due != "20" || upgrade.Order.Credit != "28" || upgrade.RedirectUrl == "" {
			t.Fatal(upgrade.Order)
		}
		if subject := checkoutContent(t, upgrade.RedirectUrl)["subject"]; subject != "Clara Cloud 订阅" {
			t.Fatalf("subscription subject: %q", subject)
		}
		for range 2 {
			updated, err := f.Billing.NotifyPayment(f.notify(t, upgrade.Order, nil))
			if err != nil || updated.State != "succeeded" || len(updated.Funds) != 2 {
				t.Fatalf("upgrade %v %v", updated, err)
			}
		}
		code, err := f.Billing.CreateCode(t.Context(), audit.Actor{}, billing.Code{TierID: "pro"})
		if err != nil {
			t.Fatal(err)
		}
		var amounts []string
		f.gateway.reply = func(c gatewayCall) (map[string]string, error) {
			if c.method != "alipay.trade.refund" {
				t.Fatalf("unexpected method %v", c)
			}
			amounts = append(amounts, c.amount)
			return map[string]string{"fund_change": "Y"}, nil
		}
		result := f.create(t, &v1.BillingPurchase{Code: code.Code}, "redeem")
		if result.RedirectUrl != "" || result.Order.Refund != "48" || result.Order.RefundState != "succeeded" || !slices.Equal(amounts, []string{"28", "20"}) {
			t.Fatalf("redeem: %v %v", result, amounts)
		}
	})
}

func TestVibePayDeadlineAndRefundNotification(t *testing.T) {
	forEachServerDatabase(t, func(t *testing.T, db *store.Store) {
		f := setupVibe(t, db)
		ctx := t.Context()
		p := &v1.BillingPurchase{Amount: "7"}
		expired := f.preview(t, p, "expired")
		expired.Provider = payment.AlipayVibePay
		first := f.create(t, p, "first").Order
		f.now = f.now.Add(14*time.Minute + time.Second)
		_, err := f.endpoints().CreateBillingOrder(ctx, preferenceRequest(expired, f.buyer))
		requireErrorDetail(t, err, "billing_quote_changed")
		f.gateway.reply = func(c gatewayCall) (map[string]string, error) {
			if c.method == "alipay.trade.close" {
				return map[string]string{}, nil
			}
			return map[string]string{"trade_status": "WAIT_BUYER_PAY", "total_amount": "7.00"}, nil
		}
		closed, err := f.Billing.ManagePayment(ctx, first.AccountId, first.Id, "continue")
		if err != nil || closed.RedirectURL != "" || closed.State != "canceled" {
			t.Fatalf("short lifetime: %v %v", closed, err)
		}
		second := f.create(t, p, "second").Order
		full := map[string]string{"trade_status": "TRADE_CLOSED", "refund_fee": "7.00"}
		refunded, err := f.Billing.NotifyPayment(f.notify(t, second, full))
		if err != nil || refunded.RefundState != "succeeded" || refunded.Refund != "7" {
			t.Fatalf("full refund %v %v", refunded, err)
		}
		if _, err = f.Billing.NotifyPayment(f.notify(t, second, nil)); err != nil || f.overview(t).Balance != "0" {
			t.Fatal("out-of-order payment", err)
		}
	})
}
