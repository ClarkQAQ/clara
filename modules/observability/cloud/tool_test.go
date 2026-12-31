package requestlog

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"clara/internal/selected/audit/cloud"
	"clara/internal/selected/billing/cloud"
	store "clara/internal/store/cloud"
	"clara/internal/testutil/postgresfixture"
)

func TestToolBilling(t *testing.T) {
	t.Run("SQLite", func(t *testing.T) { checkToolBilling(t, "") })
	t.Run("PostgreSQL", func(t *testing.T) { checkToolBilling(t, postgresfixture.DSN(t)) })
}

func checkToolBilling(t *testing.T, dsn string) {
	ctx := t.Context()
	db, err := store.Initialize(ctx, store.Config{DataRoot: t.TempDir(), DatabaseURL: dsn})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	logs := New(db)
	wallet := billing.Service{DB: db, Currency: "CNY"}
	if err := wallet.EnsureCurrency(ctx); err != nil {
		t.Fatal(err)
	}
	if err := db.Account.Create().SetID("user").SetEmail("tool@example.com").SetPasswordHash("").SetCreatedAt(0).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	start := func(kind, price string) (*ToolCharge, error) {
		if kind == "mcp" {
			return logs.StartNamedTool(ctx, wallet, "user", kind, "maps", "地图", "sse", price, 19, "地图 · route")
		}
		return logs.StartTool(ctx, wallet, "user", kind, "channel", "Instance", "deepseek", price, 19)
	}
	if _, err := start("web_search", "5"); !errors.Is(err, billing.ErrInsufficient) {
		t.Fatalf("admission = %v", err)
	}
	if _, err := start("speech", "0.000000001"); !errors.Is(err, billing.ErrInvalid) {
		t.Fatalf("overprecise rate = %v", err)
	}
	if _, err := start("mcp", "20"); !errors.Is(err, billing.ErrInsufficient) {
		t.Fatalf("MCP admission = %v", err)
	}
	free, err := start("speech", "")
	if err != nil {
		t.Fatal(err)
	}
	if err := free.Finish(ctx, 200, nil); err != nil {
		t.Fatal(err)
	}
	if err := db.Account.UpdateOneID("user").SetBillingBalance("1").Exec(ctx); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		kind, price, unit string
		quantity          int64
		callErr           error
		state, amount     string
	}{
		{"web_search", "5", "request", 0, nil, "succeeded", "0"},
		{"web_search", "5", "request", 1, nil, "succeeded", "0.005"},
		{"mcp", "20", "request", 1, nil, "succeeded", "0.02"},
		{"mcp", "0", "request", 1, nil, "succeeded", "0"},
		{"mcp", "20", "request", 0, context.Canceled, "canceled", ""},
		{"mcp", "20", "request", 0, context.DeadlineExceeded, "failed", ""},
		{"web_fetch", "3", "request", 1, nil, "succeeded", "0.003"},
		{"speech", "0.00000001", "character", 1, nil, "succeeded", "0.000000000001"},
		{"speech", "1.5", "character", 15, context.Canceled, "interrupted", "0.00225"},
		{"speech", "1.5", "character", 0, context.Canceled, "canceled", ""},
		{"document_ocr", "1.5", "page", 3, nil, "succeeded", "0.0045"},
		{"document_ocr", "1.5", "page", 0, errors.New("upstream failed"), "failed", ""},
		{"asr", "0.00000001", "second", 1, nil, "succeeded", "0.00000000000278"},
		{"asr", "0.78", "second", 120, nil, "succeeded", "0.026"},
		{"asr", "0.78", "second", 0, errors.New("upstream failed"), "failed", ""},
	} {
		charge, err := start(tc.kind, tc.price)
		if err != nil {
			t.Fatal(err)
		}
		done, cancel := context.WithCancel(ctx)
		cancel()
		results := make(chan error, 2)
		for range 2 {
			go func() { results <- charge.Finish(done, tc.quantity, tc.callErr) }()
		}
		for range 2 {
			if err := <-results; err != nil {
				t.Fatal(err)
			}
		}
		row, err := db.RequestLog.Get(ctx, charge.id)
		if err != nil {
			t.Fatal(err)
		}
		var usage Usage
		if json.Unmarshal(row.Usage, &usage) != nil || usage.Quantity == nil || *usage.Quantity != tc.quantity || usage.Unit != tc.unit ||
			row.Kind != tc.kind || row.State != tc.state || row.PriceVersion != 19 || row.Tokens != nil ||
			(row.Amount == nil) != (tc.amount == "") || row.Amount != nil && *row.Amount != tc.amount {
			t.Fatalf("unexpected %s request: %+v, usage %s", tc.kind, row, row.Usage)
		}
	}
	overview, err := wallet.Overview(ctx, "user")
	if err != nil || overview.Balance != "0.93924999999622" {
		t.Fatalf("balance = %s, %v", overview.Balance, err)
	}
	if count, err := db.BillingReservation.Query().Count(ctx); err != nil || count != 0 {
		t.Fatalf("outstanding reservations = %d, %v", count, err)
	}
	if count, err := db.BillingCharge.Query().Count(ctx); err != nil || count != 8 {
		t.Fatalf("charges = %d, %v", count, err)
	}
	own, err := logs.SnapshotAccount(ctx, "user", Filter{Kind: "document_ocr", Source: "tool"}, 0)
	if err != nil || own.Count != 2 || own.Tokens != 0 || own.Entries[0].Upstream != nil || own.Entries[0].Price != nil {
		t.Fatalf("account snapshot = %+v, %v", own, err)
	}
	admin, err := logs.Snapshot(ctx, Filter{Kind: "web_search"}, 0)
	if err != nil || admin.Count != 3 || len(admin.Running) != 0 || admin.Entries[2].Status != 402 ||
		admin.Entries[0].Upstream == nil || admin.Entries[0].Upstream.ChannelName != "Instance" {
		t.Fatalf("admin snapshot = %+v, %v", admin, err)
	}
	own, err = logs.SnapshotAccount(ctx, "user", Filter{Kind: "mcp", Source: "tool"}, 0)
	if err != nil || own.Count != 5 || own.Entries[0].Alias != "地图 · route" || own.Entries[0].Upstream != nil {
		t.Fatalf("MCP snapshot = %+v, %v", own, err)
	}
	if _, err := db.RequestLog.Delete().Exec(ctx); err != nil {
		t.Fatal(err)
	}
	entries, _, err := wallet.BalanceEntries(ctx, billing.BalanceFilter{AccountID: "user", Kind: "speech"})
	if err != nil || len(entries) != 2 || entries[0].Quantity != 15 || entries[0].ModelAlias != "" || entries[0].Delta != "-0.00225" {
		t.Fatalf("speech entries = %+v, %v", entries, err)
	}
	entries, _, err = wallet.BalanceEntries(ctx, billing.BalanceFilter{AccountID: "user", Kind: "asr"})
	if err != nil || len(entries) != 2 || entries[0].Quantity != 120 || entries[0].Delta != "-0.026" {
		t.Fatalf("ASR entries = %+v, %v", entries, err)
	}

	entries, _, err = wallet.BalanceEntries(ctx, billing.BalanceFilter{AccountID: "user", Kind: "mcp"})
	if err != nil || len(entries) != 1 || entries[0].Quantity != 1 || entries[0].Delta != "-0.02" || entries[0].ModelAlias != "地图 · route" {
		t.Fatalf("MCP entries = %+v, %v", entries, err)
	}

	_, err = wallet.SaveCatalog(ctx, audit.Actor{}, 0, billing.Settings{Tiers: []billing.Tier{{
		ID: "plan", Name: "Plan", DefaultDuration: 24 * time.Hour,
		Windows: []billing.QuotaWindow{{ID: "hour", Name: "Hourly", Period: time.Hour, Amount: "1"}},
	}}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := wallet.UpdateAccount(ctx, audit.Actor{}, "user", billing.AccountUpdate{
		IdempotencyKey: "subscribe", Operation: "open", TierID: "plan",
	}); err != nil {
		t.Fatal(err)
	}
	recognition, err := start("asr", "0.78")
	if err != nil {
		t.Fatal(err)
	}
	if err := recognition.Finish(ctx, 3, nil); err != nil {
		t.Fatal(err)
	}
	current, err := wallet.Overview(ctx, "user")
	if err != nil || current.Balance != overview.Balance || len(current.Windows) != 1 || current.Windows[0].Used != "0.00065" {
		t.Fatalf("unexpected ASR subscription settlement: %+v, %v", current, err)
	}
}
