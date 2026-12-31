package billing_test

import (
	"strings"
	"testing"
	"time"

	ent "clara/ent/cloud"
	"clara/internal/selected/agent/cloud/agenttest"
	"clara/internal/selected/audit/cloud"
	"clara/internal/selected/billing/cloud"
	turnstate "clara/internal/selected/chat/cloud/turn"
	"clara/internal/selected/chat/cloud/usage"
	"clara/pkg/model"
)

func TestAccountBillingTools(t *testing.T) {
	s := agenttest.New(t)
	ctx := t.Context()
	wallet := billing.Service{DB: s.DB, Currency: "CNY"}
	if err := wallet.EnsureCurrency(ctx); err != nil {
		t.Fatal(err)
	}
	settings, err := wallet.Catalog(ctx)
	if err != nil {
		t.Fatal(err)
	}
	settings.Tiers = append(settings.Tiers, billing.Tier{ID: "pro", Name: "Pro", DefaultDuration: 48 * time.Hour,
		Rights: billing.Rights{StorageBytes: 8192}, Windows: []billing.QuotaWindow{{ID: "day", Name: "Day", Period: 24 * time.Hour, Amount: "10"}}})
	if _, err := wallet.SaveCatalog(ctx, audit.Actor{}, settings.Revision, settings); err != nil {
		t.Fatal(err)
	}
	if _, err := wallet.UpdateAccount(ctx, audit.Actor{}, "one", billing.AccountUpdate{IdempotencyKey: "open", Operation: "open", TierID: "pro", BalanceDelta: "3"}); err != nil {
		t.Fatal(err)
	}
	if err := s.DB.Write(ctx, func(tx *ent.Tx) error {
		if err := usage.RecordUsage(ctx, tx, "one", model.Usage{TotalTokens: 82}); err != nil {
			return err
		}
		return usage.RecordUsage(ctx, tx, "two", model.Usage{TotalTokens: 99})
	}); err != nil {
		t.Fatal(err)
	}
	if err := s.DB.UsageMonth.Create().SetAccountID("one").SetMonth("2001-04").SetTokens(33).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	items, _ := s.Tools.Assemble(turnstate.Job{
		Identity: turnstate.Identity{Kind: "ordinary", Account: "one", Conversation: agenttest.OrdinaryTest(t, s).ID},
	})
	raw := agenttest.InvokeCatalog(t, items, "clara__billing__read", "overview", struct{}{})
	view := agenttest.ProjectToolValue[struct {
		Plan   billing.Overview `json:"plan"`
		Tokens int64            `json:"monthly_tokens"`
		Bytes  *int64           `json:"storage_used_bytes"`
	}](t, raw)
	if view.Tokens != 82 || view.Bytes == nil || view.Plan.Subscription == nil || !view.Plan.Subscription.Active || view.Plan.Subscription.TierID != "pro" || view.Plan.Subscription.EndsAt == 0 || view.Plan.Balance != "3" || view.Plan.Rights.StorageBytes != 8192 || len(view.Plan.Windows) != 1 || view.Plan.Windows[0].RemainingPercent != 100 || view.Plan.Windows[0].ResetsAt == 0 {
		t.Fatal(raw.Content)
	}
	for i := range 53 {
		account := "one"
		if i == 52 {
			account = "two"
		}
		row := s.DB.RequestLog.Create().SetAccountID(account).SetAlias("visible").SetProtocol("agent").SetCreatedAt(int64(100 + i)).
			SetPriceName("private-price").SetAmount("5.5").SetBillingCurrency("CNY").SetBalanceAmount("0.125").SetState("succeeded").
			SetFinishedAt(int64(101 + i)).SetUsage([]byte(`{"input_tokens":20,"output_tokens":10,"cached_tokens":5}`))
		if err := row.Exec(ctx); err != nil {
			t.Fatal(err)
		}
	}
	type page struct {
		Requests []map[string]any `json:"requests"`
		Before   int64            `json:"next_before"`
	}
	get := func(args map[string]any) page {
		t.Helper()
		result := agenttest.InvokeCatalog(t, items, "clara__billing__list_requests", "logs", args)
		if strings.Contains(result.Content, "private-price") || strings.Contains(result.Content, "5.5") {
			t.Fatal(result)
		}
		return agenttest.ProjectToolValue[page](t, result)
	}
	first := get(map[string]any{"source": "agent"})
	if len(first.Requests) != 50 || first.Before == 0 || first.Requests[0]["cache_hit_rate"] != 0.25 || first.Requests[0]["balance_amount"] != "0.125" {
		t.Fatal(first)
	}
	last := get(map[string]any{"source": "agent", "before": first.Before})
	if last.Before != 0 || len(last.Requests) != 2 {
		t.Fatal(last)
	}
	if filtered := get(map[string]any{"from": 101, "until": 104, "state": "succeeded", "model": "visible"}); len(filtered.Requests) != 3 {
		t.Fatal(filtered)
	}
	if api := get(map[string]any{"source": "api"}); len(api.Requests) != 0 {
		t.Fatal(api)
	}
}
