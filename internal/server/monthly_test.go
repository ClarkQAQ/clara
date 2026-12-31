package server

import (
	"testing"

	v1 "clara/internal/rpc/cloud/v1"
	store "clara/internal/store/cloud"
	"connectrpc.com/connect"
)

func TestSubscriptionPlanTermsRPC(t *testing.T) {
	forEachServerDatabase(t, func(t *testing.T, db *store.Store) {
		ctx := t.Context()
		f := setupCheckout(t, db)
		buyer, err := f.Auth.Authenticate(ctx, "Bearer "+f.buyer)
		if err != nil {
			t.Fatal(err)
		}
		input := &v1.BillingCatalog{Revision: f.catalog.Revision, Plans: []*v1.SubscriptionPlan{
			{Id: "standard", Name: "Standard", Term: "monthly", Published: true,
				Tiers: []*v1.SubscriptionTier{{Id: "basic", Price: "10", BalanceOnly: true}}},
			{Id: "lifetime", Name: "Lifetime", Term: "unlimited", Published: true,
				Tiers: []*v1.SubscriptionTier{{Id: "permanent", Unlimited: true}}},
		}}
		if _, err = f.endpoints().UpdateBillingCatalog(ctx, preferenceRequest(&v1.UpdateBillingCatalogRequest{Catalog: input}, f.adminToken)); err != nil {
			t.Fatal(err)
		}
		adjust := func(operation, tier, duration string) (*v1.AdminBillingOverview, error) {
			response, err := f.endpoints().UpdateAccountBilling(ctx, preferenceRequest(&v1.UpdateAccountBillingRequest{
				AccountId: buyer.ID, IdempotencyKey: operation + duration, Operation: operation, TierId: tier, Duration: duration,
			}, f.adminToken))
			if err != nil {
				return nil, err
			}
			return response.Msg.Overview, nil
		}
		if _, err := adjust("open", "basic", "720h"); connect.CodeOf(err) != connect.CodeInvalidArgument {
			t.Fatalf("custom duration on monthly plan = %v", err)
		}
		opened, err := adjust("open", "basic", "")
		if err != nil || opened.DefaultDuration != "monthly" || !opened.Billing.Subscription.Monthly || opened.Billing.Subscription.EndsAt == 0 {
			t.Fatalf("monthly activation = %v, %v", opened, err)
		}
		renewed, err := adjust("renew", "", "")
		if err != nil || renewed.DefaultDuration != "monthly" || renewed.Billing.Subscription.EndsAt <= opened.Billing.Subscription.EndsAt {
			t.Fatalf("monthly renewal = %v, %v", renewed, err)
		}
		for _, test := range []struct{ tier, term string }{{"basic", "monthly"}, {"permanent", "unlimited"}} {
			created, err := f.endpoints().CreateRedemptionCode(ctx, preferenceRequest(&v1.CreateRedemptionCodeRequest{
				Code: &v1.RedemptionCode{TierId: test.tier},
			}, f.adminToken))
			if err != nil || created.Msg.Code.Duration != test.term {
				t.Fatalf("code for %s = %v, %v", test.tier, created, err)
			}
			order := f.place(t, f.preview(t, &v1.BillingPurchase{Code: created.Msg.Code.Code}, test.tier))
			if order.Duration != test.term || order.EndsAt != f.overview(t).Subscription.EndsAt || (order.EndsAt == 0) != (test.term == "unlimited") {
				t.Fatalf("redeemed %s = %v", test.tier, order)
			}
		}
	})
}
