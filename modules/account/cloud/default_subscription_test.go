package auth

import (
	"testing"
	"time"

	ent "clara/ent/cloud"
	"clara/internal/config"
	"clara/internal/selected/audit/cloud"
	"clara/internal/selected/billing/cloud"
	"clara/internal/selected/settings/cloud"
	store "clara/internal/store/cloud"
	"clara/internal/testutil"
)

func TestNewAccountDefaultSubscription(t *testing.T) {
	testOIDCBackends(t, func(t *testing.T, databaseURL string) {
		ctx := t.Context()
		db, err := store.Initialize(ctx, store.Config{DataRoot: t.TempDir(), DatabaseURL: databaseURL})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = db.Close() })
		settings, err := runtimesettings.Open(ctx, db)
		if err != nil {
			t.Fatal(err)
		}
		service := Service{DB: db, Settings: settings, Config: config.Env{SecretsConfigKey: testutil.SecretsConfigKey}}
		owner, err := service.Register(ctx, "owner@billing.test", oidcFixturePassword)
		if err != nil {
			t.Fatal(err)
		}
		actor := audit.Actor{Identity: owner.ID}
		tier := billing.Tier{ID: "welcome", Name: "Welcome", DefaultDuration: 48 * time.Hour, Windows: []billing.QuotaWindow{
			{ID: "daily", Name: "Daily", Period: 24 * time.Hour, Amount: "10"},
		}}
		if _, err := (billing.Service{DB: db}).SaveCatalog(ctx, actor, 0, billing.Settings{Tiers: []billing.Tier{tier}, DefaultTierID: tier.ID}); err != nil {
			t.Fatal(err)
		}

		registered, err := service.Register(ctx, "new@billing.test", oidcFixturePassword)
		if err != nil {
			t.Fatal(err)
		}
		created, err := service.Create(ctx, "admin-created@billing.test", oidcFixturePassword, actor)
		if err != nil {
			t.Fatal(err)
		}
		claims := oidcClaims{Subject: "new-user", Email: "oidc@billing.test", Verified: true}
		oidcID, signedIn, err := service.oidcLogin(ctx, "issuer", claims, "UTC")
		if err != nil {
			t.Fatal(err)
		}
		oidcAccount, err := service.Authenticate(ctx, "Bearer "+signedIn.Token)
		if err != nil || oidcAccount.ID != oidcID {
			t.Fatalf("new OIDC session: %v, %v", oidcAccount, err)
		}
		if actual, _, err := service.oidcLogin(ctx, "issuer", oidcClaims{Subject: claims.Subject}, "UTC"); err != nil || actual != oidcID {
			t.Fatalf("existing OIDC sign-in: %q, %v", actual, err)
		}
		for _, value := range []*ent.Account{owner, registered, created, oidcAccount} {
			overview, err := (billing.Service{DB: db}).Overview(ctx, value.ID)
			if err != nil || overview.Subscription != nil || overview.DefaultPlan == nil || overview.DefaultPlan.TierID != tier.ID ||
				len(overview.Windows) != 1 || overview.Windows[0].ID != tier.Windows[0].ID || overview.Windows[0].ResetsAt != value.CreatedAt+tier.Windows[0].Period.Milliseconds() {
				t.Fatalf("default plan for %s = %+v, %v", value.Email, overview, err)
			}
		}
		if exists, err := db.BillingSubscription.Query().Exist(ctx); err != nil || exists {
			t.Fatalf("signup or overview created a subscription: %v, %v", exists, err)
		}
	})
}
