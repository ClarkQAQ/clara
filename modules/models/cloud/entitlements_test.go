package relay

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	ent "clara/ent/cloud"
	"clara/internal/selected/audit/cloud"
	"clara/internal/selected/billing/cloud"
	"clara/internal/testutil"
)

func checkAccountModels(t *testing.T, s *Service, account string, agent, api []string) {
	t.Helper()
	ctx := t.Context()
	models, alias, err := s.Models(ctx, account)
	var ids []string
	for _, m := range models {
		ids = append(ids, m.ID)
	}
	var expected string
	if len(agent) != 0 {
		expected = agent[0]
	}
	if err != nil || !slices.Equal(ids, agent) || alias != expected {
		t.Fatalf("%s models = %v, default = %q, err = %v, want %v", account, ids, alias, err, agent)
	}
	if err := s.DB.Read(ctx, func(tx *ent.Tx) error {
		selected, err := s.SelectModel(ctx, tx, account, "", "")
		if expected == "" && errors.Is(err, ErrModel) {
			return nil
		}
		if err == nil && (expected == "" || selected != expected) {
			t.Errorf("selected %q, want %q", selected, expected)
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
	out := httptest.NewRecorder()
	s.models(out, httptest.NewRequest(http.MethodGet, "/v1/models", nil), account)
	var body struct{ Data []struct{ ID string } }
	if err := json.Unmarshal(out.Body.Bytes(), &body); err != nil || out.Code != http.StatusOK {
		t.Fatalf("%s API listing: %d %s", account, out.Code, out.Body)
	}
	ids = nil
	for _, m := range body.Data {
		ids = append(ids, m.ID)
	}
	if !slices.Equal(ids, api) {
		t.Fatalf("%s API models = %v, want %v", account, ids, api)
	}
	managed, err := s.Managed(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for internal, want := range map[bool][]string{true: agent, false: api} {
		if internal && s.ModelDemo {
			continue
		}
		for _, m := range managed {
			var wantErr error
			if !slices.Contains(want, m.ID) {
				wantErr = ErrModel
			}
			if _, err := s.model(ctx, account, m.ID, internal); !errors.Is(err, wantErr) {
				t.Fatalf("%s model %q (internal=%v): got %v, want %v", account, m.ID, internal, err, wantErr)
			}
		}
	}
}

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
		Tiers: []billing.Tier{
			{ID: "plus", Name: "Plus", Unlimited: true, NoExpiration: true, Rights: billing.Rights{ModelIDs: []string{"private"}}},
			{ID: "all", Name: "All", Unlimited: true, NoExpiration: true},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	sub, err := s.DB.BillingSubscription.Create().SetAccountID("subscriber").SetTierID("plus").SetTierName("Plus").
		SetStartsAt(1).SetEndsAt(0).SetDefaultDurationMs(0).SetUnlimited(true).Save(ctx)
	if err != nil {
		t.Fatal(err)
	}
	check := func(account string, want ...string) {
		t.Helper()
		checkAccountModels(t, s, account, want, want)
	}
	check("subscriber", "private")
	check("other", "public")
	check("subscriber", "private")
	settings.DefaultTierID = "all"
	settings, err = catalog.SaveCatalog(ctx, audit.Actor{}, settings.Revision, settings)
	if err != nil {
		t.Fatal(err)
	}
	check("subscriber", "private")
	check("other", "private", "public")
	if err := s.DB.BillingSubscription.UpdateOneID(sub.ID).SetEndsAt(time.Now().UnixMilli()).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	check("subscriber", "private", "public")
	settings.DefaultTierID = ""
	if _, err := catalog.SaveCatalog(ctx, audit.Actor{}, settings.Revision, settings); err != nil {
		t.Fatal(err)
	}
	check("subscriber", "public")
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

func TestPublicModelAllowlistAndAudience(t *testing.T) {
	ctx := t.Context()
	s, channel := catalogCacheFixture(t)
	if err := testutil.Account(ctx, s.DB, "reader", "reader@test.local"); err != nil {
		t.Fatal(err)
	}
	for _, m := range []Model{
		{ID: "agent", InternalEnabled: true},
		{ID: "api", APIEnabled: true},
		{ID: "disabled"},
		{ID: "omitted", InternalEnabled: true, APIEnabled: true},
	} {
		m.Candidates = []Candidate{{ChannelID: channel.ID, Model: "primary"}}
		if _, err := s.PutModel(ctx, audit.Actor{}, m); err != nil {
			t.Fatal(err)
		}
	}
	catalog := billing.Service{DB: s.DB}
	settings, err := catalog.SaveCatalog(ctx, audit.Actor{}, 0, billing.Settings{
		DefaultTierID: "basic",
		Tiers: []billing.Tier{{ID: "basic", Name: "Basic", Unlimited: true, NoExpiration: true,
			Rights: billing.Rights{ModelIDs: []string{"agent", "api", "disabled"}}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	checkAccountModels(t, s, "reader", []string{"agent"}, []string{"api"})
	for _, internal := range []bool{true, false} {
		out := httptest.NewRecorder()
		s.execute(out, httptest.NewRequest(http.MethodPost, "/v1/responses", strings.NewReader(`{"model":"omitted","input":"test"}`)), "reader", internal, nil)
		if out.Code != http.StatusNotFound {
			t.Fatalf("unlisted public model: %d %s", out.Code, out.Body)
		}
	}
	settings.Tiers[0].Rights.ModelIDs = []string{"disabled"}
	if _, err := catalog.SaveCatalog(ctx, audit.Actor{}, settings.Revision, settings); err != nil {
		t.Fatal(err)
	}
	checkAccountModels(t, s, "reader", nil, nil)
	if _, err := s.AgentModel(ctx, "reader", "agent", ""); !errors.Is(err, ErrModel) {
		t.Fatalf("agent with revoked model: %v", err)
	}
	checkAccountModels(t, &Service{DB: s.DB, ModelDemo: true}, "reader", []string{"demo"}, nil)
}
