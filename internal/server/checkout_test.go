package server

import (
	"strconv"
	"strings"
	"testing"
	"time"

	"clara/internal/config"
	v1 "clara/internal/rpc/cloud/v1"
	auth "clara/internal/selected/account/cloud"
	runtimesettings "clara/internal/selected/settings/cloud"
	store "clara/internal/store/cloud"
	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"
)

type checkoutFixture struct {
	*Server
	adminToken, buyer, other string
	catalog                  *v1.BillingCatalog
}

func setupCheckout(t *testing.T, db *store.Store) checkoutFixture {
	t.Helper()
	ctx := t.Context()
	settings, err := runtimesettings.Open(ctx, db)
	if err != nil {
		t.Fatal(err)
	}
	app := &Server{Context: Context{Auth: auth.Service{DB: db, Settings: settings, Config: config.Env{BillingCurrency: "CNY", PaymentDebugEnabled: true}}}}
	if err := app.endpoints().BillingService().EnsureCurrency(ctx); err != nil {
		t.Fatal(err)
	}
	token := func(name string, admin bool) string {
		account := seedServerAccount(t, ctx, db, name+"@checkout.test", admin)
		value, err := app.Auth.Issue(ctx, account.ID)
		if err != nil {
			t.Fatal(err)
		}
		return value
	}
	f := checkoutFixture{Server: app, adminToken: token("admin", true), buyer: token("buyer", false), other: token("other", false)}
	input := &v1.BillingCatalog{
		Plans: []*v1.SubscriptionPlan{
			{Id: "pro", Name: "Pro", Published: true, Term: "monthly", Tiers: []*v1.SubscriptionTier{{
				Id: "pro", Price: "28",
				Rights:  &v1.BillingRights{PersonalAgent: true, StorageBytes: 1024, ModelIds: []string{"pro-model"}},
				Windows: []*v1.SubscriptionQuotaWindow{{Id: "internal", Name: "Daily", Period: "24h", Amount: "987.65"}},
			}}},
			{Id: "draft", Name: "Private tier", Term: "monthly", Tiers: []*v1.SubscriptionTier{{Id: "draft", Price: "28", Unlimited: true}}},
			{Id: "retired", Name: "Retired", Term: "monthly", Archived: true, Tiers: []*v1.SubscriptionTier{{Id: "retired", Price: "28", Unlimited: true}}},
		},
		Topups: []*v1.BillingTopup{{Id: "bundle", Amount: "100", Price: "90"}},
	}
	result, err := app.endpoints().UpdateBillingCatalog(ctx, preferenceRequest(&v1.UpdateBillingCatalogRequest{Catalog: input}, f.adminToken))
	if err != nil {
		t.Fatal(err)
	}
	f.catalog = result.Msg.Catalog
	return f
}

func (f checkoutFixture) preview(t *testing.T, p *v1.BillingPurchase, key string) *v1.CreateBillingOrderRequest {
	t.Helper()
	resp, err := f.endpoints().PreviewBillingOrder(t.Context(), preferenceRequest(&v1.PreviewBillingOrderRequest{Purchase: p}, f.buyer))
	if err != nil || resp.Msg.Token == "" || resp.Msg.Quote.Currency != "CNY" || resp.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("preview: %v %v", resp, err)
	}
	req := &v1.CreateBillingOrderRequest{Purchase: p, IdempotencyKey: key, Token: resp.Msg.Token}
	if resp.Msg.Quote.Due != "0" {
		req.Provider = "debug"
	}
	return req
}

func (f checkoutFixture) place(t *testing.T, req *v1.CreateBillingOrderRequest) *v1.BillingOrder {
	t.Helper()
	resp, err := f.endpoints().CreateBillingOrder(t.Context(), preferenceRequest(req, f.buyer))
	if err != nil || resp.Msg.Order.Id == "" || resp.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("create order: %v %v", resp, err)
	}
	return resp.Msg.Order
}

func (f checkoutFixture) resolve(t *testing.T, id, result, state string) *v1.BillingOrder {
	t.Helper()
	resp, err := f.endpoints().ResolveDebugPayment(t.Context(), preferenceRequest(&v1.ResolveDebugPaymentRequest{Id: id, Result: result}, f.buyer))
	if err != nil || resp.Msg.Order.State != state || resp.Msg.Order.Id != id {
		t.Fatalf("resolve %s, want %s: %v %v", result, state, resp, err)
	}
	return resp.Msg.Order
}

func (f checkoutFixture) overview(t *testing.T) *v1.BillingOverview {
	t.Helper()
	resp, err := f.endpoints().GetMyBillingOverview(t.Context(), preferenceRequest(&v1.GetMyBillingOverviewRequest{}, f.buyer))
	if err != nil {
		t.Fatal(err)
	}
	return resp.Msg.Overview
}

func TestCheckoutRPCPaymentAndAccountIsolation(t *testing.T) {
	forEachServerDatabase(t, func(t *testing.T, db *store.Store) {
		ctx := t.Context()
		f := setupCheckout(t, db)
		req := f.preview(t, &v1.BillingPurchase{TopupId: "bundle"}, "first")
		f.Auth.Config.PaymentDebugEnabled = false
		options, err := f.endpoints().GetBillingPreferences(ctx, preferenceRequest(&v1.GetBillingPreferencesRequest{}, f.buyer))
		if err != nil || len(options.Msg.Preferences.Providers) != 0 {
			t.Fatalf("disabled providers: %v %v", options, err)
		}
		if _, err := f.endpoints().CreateBillingOrder(ctx, preferenceRequest(req, f.buyer)); connect.CodeOf(err) != connect.CodeInvalidArgument {
			t.Fatalf("accepted payment with debug disabled: %v", err)
		}
		f.Auth.Config.PaymentDebugEnabled = true
		for _, provider := range []string{"wechat", "alipay", "paypal", "stripe"} {
			req.Provider = provider
			if _, err := f.endpoints().CreateBillingOrder(ctx, preferenceRequest(req, f.buyer)); connect.CodeOf(err) != connect.CodeInvalidArgument {
				t.Fatalf("unavailable provider %s: %v", provider, err)
			}
		}
		req.Provider = "debug"
		if _, err := f.endpoints().CreateBillingOrder(ctx, preferenceRequest(req, f.other)); connect.CodeOf(err) != connect.CodeInvalidArgument {
			t.Fatalf("reused another account's quote: %v", err)
		}
		order := f.place(t, req)
		if order.Kind != "recharge" || order.Due != "90" || order.Amount != "100" || order.State != "pending" || !proto.Equal(order, f.place(t, req)) {
			t.Fatalf("pending top-up or retry: %v", order)
		}
		conflict := f.preview(t, &v1.BillingPurchase{Amount: "10"}, req.IdempotencyKey)
		if _, err := f.endpoints().CreateBillingOrder(ctx, preferenceRequest(conflict, f.buyer)); connect.CodeOf(err) != connect.CodeFailedPrecondition {
			t.Fatalf("reused an idempotency key for a different top-up: %v", err)
		}
		filter := &v1.ListBillingOrdersRequest{AccountId: order.AccountId, Id: order.Id}
		rows, err := f.endpoints().ListBillingOrders(ctx, preferenceRequest(filter, f.other))
		if err != nil || len(rows.Msg.Orders) != 0 {
			t.Fatalf("another user's order was visible: %v %v", rows, err)
		}
		filter.Admin = true
		if _, err := f.endpoints().ListBillingOrders(ctx, preferenceRequest(filter, f.other)); connect.CodeOf(err) != connect.CodePermissionDenied {
			t.Fatalf("member accessed admin orders: %v", err)
		}
		result := &v1.ResolveDebugPaymentRequest{Id: order.Id, Result: "succeeded"}
		if _, err := f.endpoints().ResolveDebugPayment(ctx, preferenceRequest(result, f.other)); connect.CodeOf(err) != connect.CodeNotFound {
			t.Fatalf("member settled another user's order: %v", err)
		}
		f.Auth.Config.PaymentDebugEnabled = false
		if _, err := f.endpoints().ResolveDebugPayment(ctx, preferenceRequest(result, f.buyer)); connect.CodeOf(err) != connect.CodeInvalidArgument {
			t.Fatalf("resolved payment with debug disabled: %v", err)
		}
		f.Auth.Config.PaymentDebugEnabled = true
		f.resolve(t, order.Id, "processing", "processing")
		if balance := f.overview(t).Balance; balance != "0" {
			t.Fatalf("premature credit: %s", balance)
		}
		paid := f.resolve(t, order.Id, "succeeded", "succeeded")
		f.resolve(t, order.Id, "succeeded", "succeeded")
		if !proto.Equal(paid, f.place(t, req)) {
			t.Fatal("retry did not return the settled order")
		}
		rows, err = f.endpoints().ListBillingOrders(ctx, preferenceRequest(filter, f.adminToken))
		adminOrder := proto.CloneOf(paid)
		adminOrder.AccountReference = &v1.AccountReference{Id: paid.AccountId, Label: "buyer"}
		if err != nil || len(rows.Msg.Orders) != 1 || !proto.Equal(rows.Msg.Orders[0], adminOrder) {
			t.Fatalf("admin order history: %v %v", rows, err)
		}
		for _, state := range []string{"failed", "canceled"} {
			attempt := f.place(t, f.preview(t, &v1.BillingPurchase{Amount: "0.25"}, state))
			f.resolve(t, attempt.Id, state, state)
			f.resolve(t, attempt.Id, "succeeded", state)
		}
		entries, err := f.endpoints().ListBalanceEntries(ctx, preferenceRequest(&v1.ListBalanceEntriesRequest{}, f.buyer))
		if err != nil || len(entries.Msg.Entries) != 1 || entries.Msg.Entries[0].Reference != paid.Id ||
			entries.Msg.Entries[0].Delta != "100" || entries.Msg.Entries[0].AccountReference != nil || f.overview(t).Balance != "100" {
			t.Fatalf("top-up and balance entries diverged: %v %v", entries, err)
		}
		if err := db.Account.UpdateOneID(paid.AccountId).SetDisplayName("小林").Exec(ctx); err != nil {
			t.Fatal(err)
		}
		entries, err = f.endpoints().ListBalanceEntries(ctx, preferenceRequest(&v1.ListBalanceEntriesRequest{Admin: true, AccountId: paid.AccountId}, f.adminToken))
		if err != nil || len(entries.Msg.Entries) != 1 || !proto.Equal(entries.Msg.Entries[0].AccountReference, &v1.AccountReference{Id: paid.AccountId, Label: "小林"}) {
			t.Fatalf("admin balance entry after rename: %v %v", entries, err)
		}
	})
}

func TestCheckoutRPCCatalogAndSubscriptionConsistency(t *testing.T) {
	forEachServerDatabase(t, func(t *testing.T, db *store.Store) {
		ctx := t.Context()
		f := setupCheckout(t, db)
		public, err := f.endpoints().GetBillingCatalog(ctx, preferenceRequest(&v1.GetBillingCatalogRequest{}, f.buyer))
		if err != nil || len(public.Msg.Catalog.Plans) != 1 || len(public.Msg.Catalog.Plans[0].Tiers) != 1 || public.Msg.Catalog.Plans[0].Tiers[0].Id != "pro" ||
			strings.Contains(public.Msg.String(), "internal") || strings.Contains(public.Msg.String(), "987.65") {
			t.Fatalf("unexpected public catalog: %v %v", public, err)
		}
		for _, id := range []string{"draft", "retired"} {
			req := &v1.PreviewBillingOrderRequest{Purchase: &v1.BillingPurchase{TierId: id, OfferId: id}}
			if _, err := f.endpoints().PreviewBillingOrder(ctx, preferenceRequest(req, f.buyer)); connect.CodeOf(err) != connect.CodeInvalidArgument {
				t.Fatalf("previewed hidden tier %q: %v", id, err)
			}
		}
		product := &v1.BillingPurchase{TierId: "pro", OfferId: "pro"}
		req := f.preview(t, product, "old")
		old := f.place(t, req)
		f.catalog.Plans[0].Tiers[0].Price = "30"
		if _, err := f.endpoints().UpdateBillingCatalog(ctx, preferenceRequest(&v1.UpdateBillingCatalogRequest{Catalog: f.catalog}, f.adminToken)); err != nil {
			t.Fatal(err)
		}
		req.IdempotencyKey = "stale"
		if _, err := f.endpoints().CreateBillingOrder(ctx, preferenceRequest(req, f.buyer)); connect.CodeOf(err) != connect.CodeInvalidArgument {
			t.Fatalf("accepted stale quote: %v", err)
		}
		f.resolve(t, old.Id, "succeeded", "expired")
		if f.overview(t).Subscription.GetActive() {
			t.Fatal("expired order granted a subscription")
		}
		first := f.place(t, f.preview(t, product, "first"))
		second := f.place(t, f.preview(t, product, "second"))
		paid := f.resolve(t, first.Id, "succeeded", "succeeded")
		f.resolve(t, second.Id, "succeeded", "expired")
		current := f.overview(t)
		if paid.Price != "30" || paid.Operation != "open" || !current.Subscription.GetActive() ||
			current.Subscription.EndsAt != paid.EndsAt || current.Subscription.TierId != paid.TierId || !current.Rights.PersonalAgent || current.Rights.StorageBytes != 1024 {
			t.Fatalf("paid order and rights diverged: %v %v", paid, current)
		}
	})
}

func TestPublishedTierWithoutOffers(t *testing.T) {
	forEachServerDatabase(t, func(t *testing.T, db *store.Store) {
		ctx := t.Context()
		f := setupCheckout(t, db)
		product := &v1.BillingPurchase{TierId: "pro", OfferId: "pro"}
		order := f.place(t, f.preview(t, product, "first"))
		f.resolve(t, order.Id, "succeeded", "succeeded")

		save := func() error {
			_, err := f.endpoints().UpdateBillingCatalog(ctx, preferenceRequest(&v1.UpdateBillingCatalogRequest{Catalog: f.catalog}, f.adminToken))
			return err
		}
		f.catalog.Plans[0].Tiers[0].Price = "0"
		requireErrorDetail(t, save(), "billing_offer_invalid")
		f.catalog.Plans[0].Tiers[0].Price = ""
		if err := save(); err != nil {
			t.Fatal(err)
		}
		public, err := f.endpoints().GetBillingCatalog(ctx, preferenceRequest(&v1.GetBillingCatalogRequest{}, f.buyer))
		if err != nil || len(public.Msg.Catalog.Plans) != 1 || len(public.Msg.Catalog.Plans[0].Tiers) != 1 || public.Msg.Catalog.Plans[0].Tiers[0].Id != "pro" || len(public.Msg.Catalog.Plans[0].Tiers[0].Offers) != 0 {
			t.Fatalf("catalog without offers: %v %v", public, err)
		}
		_, err = f.endpoints().PreviewBillingOrder(ctx, preferenceRequest(&v1.PreviewBillingOrderRequest{Purchase: product}, f.buyer))
		requireErrorDetail(t, err, "billing_offer_unavailable")
		_, err = f.endpoints().UpdateBillingPreferences(ctx, preferenceRequest(&v1.UpdateBillingPreferencesRequest{
			Section: "renew", Preferences: &v1.BillingPreferences{AutoRenew: true, OfferId: product.OfferId},
		}, f.buyer))
		requireErrorDetail(t, err, "billing_offer_unavailable")
	})
}

func TestBillingOrderTabs(t *testing.T) {
	forEachServerDatabase(t, func(t *testing.T, db *store.Store) {
		ctx := t.Context()
		f := setupCheckout(t, db)
		first := f.place(t, f.preview(t, &v1.BillingPurchase{TierId: "pro", OfferId: "pro"}, "subscription"))
		for i := range 50 {
			f.place(t, f.preview(t, &v1.BillingPurchase{TopupId: "bundle"}, "topup-"+strconv.Itoa(i)))
		}
		code, err := f.endpoints().CreateRedemptionCode(ctx, preferenceRequest(&v1.CreateRedemptionCodeRequest{
			Code: &v1.RedemptionCode{Amount: "1"},
		}, f.adminToken))
		if err != nil {
			t.Fatal(err)
		}
		gift := f.place(t, f.preview(t, &v1.BillingPurchase{Code: code.Msg.Code.Code}, "gift"))
		list := func(filter *v1.ListBillingOrdersRequest, token string) *v1.ListBillingOrdersResponse {
			t.Helper()
			rows, err := f.endpoints().ListBillingOrders(ctx, preferenceRequest(filter, token))
			if err != nil {
				t.Fatal(err)
			}
			return rows.Msg
		}
		page := list(&v1.ListBillingOrdersRequest{ExcludeRedemptions: true}, f.buyer)
		if len(page.Orders) != 50 || page.NextBefore == 0 {
			t.Fatal("purchases should fill the first page")
		}
		for _, order := range page.Orders {
			if order.Kind != "recharge" || order.AccountReference != nil {
				t.Fatalf("unexpected personal order: %v", order)
			}
		}
		next := list(&v1.ListBillingOrdersRequest{ExcludeRedemptions: true, Before: page.NextBefore}, f.buyer)
		if len(next.Orders) != 1 || next.Orders[0].Id != first.Id || next.NextBefore != 0 {
			t.Fatal("subscription missing on second page")
		}
		redeemed := list(&v1.ListBillingOrdersRequest{Kind: "redeem"}, f.buyer)
		if len(redeemed.Orders) != 1 || redeemed.Orders[0].Id != gift.Id || redeemed.NextBefore != 0 {
			t.Fatal("unexpected redemption history")
		}
		all := list(&v1.ListBillingOrdersRequest{Admin: true}, f.adminToken)
		if len(all.Orders) != 50 || all.Orders[0].Id != gift.Id || all.Orders[1].Kind != "recharge" {
			t.Fatal("admin history should include purchases and redemptions")
		}
		rest := list(&v1.ListBillingOrdersRequest{Admin: true, Before: all.NextBefore}, f.adminToken)
		if len(rest.Orders) != 2 {
			t.Fatalf("second admin page: %v", rest)
		}
		for _, order := range append(all.Orders, rest.Orders...) {
			if order.AccountReference.GetLabel() != "buyer" || order.AccountReference.Id != order.AccountId {
				t.Fatalf("missing account on admin order: %v", order)
			}
		}
	})
}

func TestCheckoutRPCRedemption(t *testing.T) {
	forEachServerDatabase(t, func(t *testing.T, db *store.Store) {
		ctx := t.Context()
		f := setupCheckout(t, db)
		f.Auth.Config.PaymentDebugEnabled = false
		create := &v1.CreateRedemptionCodeRequest{Code: &v1.RedemptionCode{Code: "gift", Amount: "5.25", MaxUses: 1, ExpiresAt: time.Now().Add(time.Hour).UnixMilli()}}
		if _, err := f.endpoints().CreateRedemptionCode(ctx, preferenceRequest(create, f.buyer)); connect.CodeOf(err) != connect.CodePermissionDenied {
			t.Fatalf("member created a code: %v", err)
		}
		if _, err := f.endpoints().ListRedemptionCodes(ctx, preferenceRequest(&v1.ListRedemptionCodesRequest{}, f.buyer)); connect.CodeOf(err) != connect.CodePermissionDenied {
			t.Fatalf("member accessed codes: %v", err)
		}
		if _, err := f.endpoints().CreateRedemptionCode(ctx, preferenceRequest(create, f.adminToken)); err != nil {
			t.Fatal(err)
		}
		req := f.preview(t, &v1.BillingPurchase{Code: " gift "}, "redeem")
		status := &v1.SetRedemptionCodeStatusRequest{Code: "GIFT", Disabled: true}
		if _, err := f.endpoints().SetRedemptionCodeStatus(ctx, preferenceRequest(status, f.adminToken)); err != nil {
			t.Fatal(err)
		}
		if _, err := f.endpoints().CreateBillingOrder(ctx, preferenceRequest(req, f.buyer)); connect.CodeOf(err) != connect.CodeInvalidArgument {
			t.Fatalf("redeemed a disabled code: %v", err)
		}
		status.Disabled = false
		if _, err := f.endpoints().SetRedemptionCodeStatus(ctx, preferenceRequest(status, f.adminToken)); err != nil {
			t.Fatal(err)
		}
		gift := f.place(t, req)
		if gift.Kind != "redeem" || gift.Code != "GIFT" || gift.State != "succeeded" || !proto.Equal(gift, f.place(t, req)) || f.overview(t).Balance != "5.25" {
			t.Fatalf("unexpected redemption: %v", gift)
		}
		if _, err := f.endpoints().PreviewBillingOrder(ctx, preferenceRequest(&v1.PreviewBillingOrderRequest{Purchase: req.Purchase}, f.other)); connect.CodeOf(err) != connect.CodeInvalidArgument {
			t.Fatalf("reused a spent code: %v", err)
		}
		codes, err := f.endpoints().ListRedemptionCodes(ctx, preferenceRequest(&v1.ListRedemptionCodesRequest{Search: "gift"}, f.adminToken))
		if err != nil || len(codes.Msg.Codes) != 1 || codes.Msg.Codes[0].Used != 1 {
			t.Fatalf("redemption count: %v %v", codes, err)
		}
		f.catalog.Plans[0].Term = "unlimited"
		saveGroupedCatalog(t, f.Server, f.adminToken, f.catalog)
		create.Code = &v1.RedemptionCode{TierId: "pro", Duration: "unlimited"}
		result, err := f.endpoints().CreateRedemptionCode(ctx, preferenceRequest(create, f.adminToken))
		if err != nil || result.Msg.Code.Code == "" || result.Msg.Code.Duration != "unlimited" {
			t.Fatalf("permanent subscription code: %v %v", result, err)
		}
		grant := f.place(t, f.preview(t, &v1.BillingPurchase{Code: result.Msg.Code.Code}, "plan"))
		current := f.overview(t)
		if grant.Provider != "" || grant.State != "succeeded" || !current.Subscription.GetActive() || current.Subscription.EndsAt != 0 || current.Subscription.TierId != "pro" {
			t.Fatalf("permanent subscription: %v %v", grant, current)
		}
	})
}
