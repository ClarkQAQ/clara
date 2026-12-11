package auth

import (
	"context"
	"errors"
	"testing"
	"time"

	"clara/internal/audit"
	"clara/internal/billing"
	"clara/internal/config"
	"clara/internal/db/ent"
	"clara/internal/db/ent/account"
	"clara/internal/db/ent/billingsubscription"
	"clara/internal/db/entstore"
	"clara/internal/runtimesettings"
	"clara/internal/testutil"
)

func TestNewAccountDefaultSubscription(t *testing.T) {
	testOIDCBackends(t, func(t *testing.T, databaseURL string) {
		ctx := t.Context()
		db, err := entstore.Initialize(ctx, entstore.Config{DataRoot: t.TempDir(), DatabaseURL: databaseURL})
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
		if _, err := settings.Update(ctx, actor, 0, func(value *runtimesettings.Values) error {
			value.Billing = billing.Settings{Tiers: []billing.Tier{tier}, DefaultTierID: tier.ID}
			return nil
		}); err != nil {
			t.Fatal(err)
		}

		injected := errors.New("cannot create quota window")
		failWindow := true
		db.BillingWindow.Use(func(next ent.Mutator) ent.Mutator {
			return ent.MutateFunc(func(ctx context.Context, mutation ent.Mutation) (ent.Value, error) {
				if failWindow {
					return nil, injected
				}
				return next.Mutate(ctx, mutation)
			})
		})
		const email = "new@billing.test"
		if _, err := service.Register(ctx, email, oidcFixturePassword); !errors.Is(err, injected) {
			t.Fatalf("registration with failed quota window = %v", err)
		}
		if exists, err := db.Account.Query().Where(account.EmailEQ(email)).Exist(ctx); err != nil || exists {
			t.Fatalf("failed registration persisted the account: %v, %v", exists, err)
		}
		if exists, err := db.BillingSubscription.Query().Exist(ctx); err != nil || exists {
			t.Fatalf("failed registration or existing account received a subscription: %v, %v", exists, err)
		}
		failWindow = false
		registered, err := service.Register(ctx, email, oidcFixturePassword)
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
		for _, value := range []*ent.Account{registered, created, oidcAccount} {
			subscription, err := db.BillingSubscription.Query().Where(billingsubscription.AccountIDEQ(value.ID)).Only(ctx)
			if err != nil || subscription.TierID != tier.ID || subscription.StartsAt != value.CreatedAt ||
				subscription.EndsAt != value.CreatedAt+tier.DefaultDuration.Milliseconds() {
				t.Fatalf("subscription for %s = %v, %v", value.Email, subscription, err)
			}
			overview, err := (billing.Service{DB: db}).Overview(ctx, value.ID)
			if err != nil || len(overview.Windows) != 1 || overview.Windows[0].ID != tier.Windows[0].ID {
				t.Fatalf("quota windows for %s = %v, %v", value.Email, overview.Windows, err)
			}
		}
	})
}
