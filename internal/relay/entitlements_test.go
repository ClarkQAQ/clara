package relay

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"clara/internal/audit"
	"clara/internal/billing"
	"clara/internal/db/ent"
	"clara/internal/testutil"
)

func TestSubscriptionModelVisibilityAndExpiry(t *testing.T) {
	ctx := t.Context()
	s, channel := catalogCacheFixture(t)
	for _, owner := range []string{"subscriber", "other"} {
		if err := testutil.Account(ctx, s.DB, owner, owner+"@test.local"); err != nil {
			t.Fatal(err)
		}
	}
	for _, alias := range []string{"private", "public"} {
		if _, err := s.PutModel(ctx, audit.Actor{}, Model{
			ID: alias, APIEnabled: true, InternalEnabled: true, SubscriptionOnly: alias == "private",
			Candidates: []Candidate{{ChannelID: channel.ID, Model: "primary"}},
		}); err != nil {
			t.Fatal(err)
		}
	}
	catalog := billing.Service{DB: s.DB}
	settings, err := catalog.SaveCatalog(ctx, audit.Actor{}, 0, billing.Settings{
		Tiers: []billing.Tier{{ID: "plus", Name: "Plus", Unlimited: true, NoExpiration: true, Rights: billing.Rights{ModelIDs: []string{"private"}}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	sub, err := s.DB.BillingSubscription.Create().SetAccountID("subscriber").SetTierID("plus").SetTierName("Plus").
		SetStartsAt(1).SetEndsAt(0).SetDefaultDurationMs(0).SetUnlimited(true).Save(ctx)
	if err != nil {
		t.Fatal(err)
	}
	check := func(account string, want int, expected string) {
		t.Helper()
		models, alias, err := s.Models(ctx, account)
		if err != nil || len(models) != want || alias != expected {
			t.Fatalf("%s models = %+v, default = %q, err = %v", account, models, alias, err)
		}
		if err := s.DB.Read(ctx, func(tx *ent.Tx) error {
			selected, err := s.SelectModel(ctx, tx, account, "", "")
			if err == nil && selected != expected {
				t.Errorf("selected %q, want %q", selected, expected)
			}
			return err
		}); err != nil {
			t.Fatal(err)
		}
		out := httptest.NewRecorder()
		s.models(out, httptest.NewRequest(http.MethodGet, "/v1/models", nil), account)
		if out.Code != 200 || strings.Contains(out.Body.String(), "private") != (want == 2) {
			t.Fatalf("%s API listing: %d %s", account, out.Code, out.Body.String())
		}
	}
	check("subscriber", 2, "private")
	check("other", 1, "public")
	check("subscriber", 2, "private")
	if err := s.DB.BillingSubscription.UpdateOneID(sub.ID).SetEndsAt(time.Now().UnixMilli()).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	check("subscriber", 1, "public")
	if _, err := s.SelectModel(ctx, nil, "subscriber", "private", ""); !errors.Is(err, ErrModel) {
		t.Fatalf("select after expiry: %v", err)
	}
	for _, internal := range []bool{true, false} {
		out := httptest.NewRecorder()
		s.execute(out, httptest.NewRequest(http.MethodPost, "/v1/responses", strings.NewReader(`{"model":"private","input":"test"}`)), "subscriber", internal, nil)
		if out.Code != http.StatusNotFound {
			t.Fatalf("unpriced model after expiry: %d %s", out.Code, out.Body.String())
		}
	}
	settings.DefaultTierID = "plus"
	if _, err := catalog.SaveCatalog(ctx, audit.Actor{}, settings.Revision, settings); err != nil {
		t.Fatal(err)
	}
	check("subscriber", 2, "private")
	check("other", 2, "private")
	channels, models := exportRouting(t, s, true, true)
	target := backupRelay(t, 2, "")
	if err := applyRouting(t, target, channels, models, false, ""); err != nil {
		t.Fatal(err)
	}
	restored, err := modelConfig(ctx, target.DB.Client, "private")
	if err != nil || !restored.SubscriptionOnly {
		t.Fatalf("restored model = %+v, %v", restored, err)
	}
}
