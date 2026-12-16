package billing_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"testing"
	"time"

	"clara/internal/audit"
	"clara/internal/billing"
	"clara/internal/db/ent/account"
	"clara/internal/requestlog"
	"clara/internal/testutil/postgresfixture"
)

func TestLegacyCatalogUpgrade(t *testing.T) {
	raw := []byte(`{"default_tier_id":"pro","base":{"personal_agent":true,"storage_bytes":500,"asr":{"channel_id":"asr"},"search":{"channel_id":"web"},"speech":{"channel_id":"voice"},"document":{"channel_id":"ocr"}},"tiers":[
		{"id":"pro","name":"Pro","no_expiration":true,"unlimited":true,"inherit_storage":true,"rights":{"search":{"inherit":true},"speech":{"inherit":true},"document":{"inherit":true}}},
		{"id":"lite","name":"Lite","no_expiration":true,"balance_only":true,"rights":{"storage_bytes":123,"asr":{}}}
	]}`)
	catalog, err := billing.DecodeSettings(raw)
	if err != nil {
		t.Fatal(err)
	}
	pro, lite := catalog.Tiers[0].Rights, catalog.Tiers[1].Rights
	if catalog.DefaultTierID != "" || pro.StorageBytes != 500 || pro.PersonalAgent || pro.ASR == nil || pro.ASR.ChannelID != "asr" ||
		pro.Search.ChannelID != "web" || pro.Speech.ChannelID != "voice" || pro.Document.ChannelID != "ocr" ||
		lite.StorageBytes != 123 || lite.ASR != nil || lite.Search.ChannelID != "" {
		t.Fatalf("legacy catalog = %+v", catalog)
	}
	copy := catalog.Clone()
	copy.Tiers[0].Rights.ASR.ChannelID = "other"
	if pro.ASR.ChannelID != "asr" {
		t.Fatal("clone shares ASR rights with its source")
	}
	encoded, err := json.Marshal(catalog)
	if err != nil || bytes.Contains(encoded, []byte("inherit")) || bytes.Contains(encoded, []byte("default_tier_id")) || bytes.Contains(encoded, []byte(`"base"`)) {
		t.Fatalf("legacy fields survived upgrade: %s, %v", encoded, err)
	}
}

func TestUpgradeDefaultTier(t *testing.T) {
	t.Run("SQLite", func(t *testing.T) { checkUpgradeDefaultTier(t, "") })
	t.Run("PostgreSQL", func(t *testing.T) { checkUpgradeDefaultTier(t, postgresfixture.DSN(t)) })
}

func checkUpgradeDefaultTier(t *testing.T, dsn string) {
	ctx := t.Context()
	svc, catalog, now := newBillingFixture(t, dsn)
	initial := update(t, svc, billing.AccountUpdate{Operation: "open", TierID: "pro", IdempotencyKey: "open"})
	id, err := reserve(t, svc, *now)
	if err != nil {
		t.Fatal(err)
	}
	finish(t, svc, id, "2")
	catalog.LegacyDefaultTierID = "pro"
	catalog.LegacyBase = &billing.Rights{PersonalAgent: true, StorageBytes: 128}
	catalog.Tiers[0].LegacyInheritStorage = true
	raw, err := json.Marshal(catalog)
	if err != nil {
		t.Fatal(err)
	}
	if err := svc.DB.BillingCatalog.UpdateOneID(1).SetSettings(raw).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	if err := svc.EnsureCurrency(ctx); err != nil {
		t.Fatal(err)
	}
	row, err := svc.DB.BillingCatalog.Get(ctx, 1)
	if err != nil || row.Revision != catalog.Revision || bytes.Contains(row.Settings, []byte("default_tier_id")) ||
		bytes.Contains(row.Settings, []byte("inherit_storage")) || bytes.Contains(row.Settings, []byte(`"base"`)) {
		t.Fatalf("stored catalog after upgrade = %v, %v", row, err)
	}
	if value := overview(t, svc); value.Subscription.ID != initial.Subscription.ID || value.Subscription.EndsAt != initial.Subscription.EndsAt ||
		value.Rights.StorageBytes != 128 || value.Windows[0].Used != "2" {
		t.Fatalf("upgrade changed active subscription: %+v", value)
	}
	*now = time.UnixMilli(initial.Subscription.EndsAt)
	if value := overview(t, svc); value.DefaultPlan != nil || !value.Rights.StorageDisabled || value.Rights.PersonalAgent {
		t.Fatalf("legacy signup grant became a fallback: %+v", value)
	}
	current, err := svc.Catalog(ctx)
	if err != nil {
		t.Fatal(err)
	}
	current.DefaultTierID = "pro"
	if _, err := svc.SaveCatalog(ctx, audit.Actor{}, current.Revision, current); err != nil {
		t.Fatal(err)
	}
	if err := svc.EnsureCurrency(ctx); err != nil {
		t.Fatal(err)
	}
	if value := overview(t, svc); value.DefaultPlan == nil || value.DefaultPlan.TierID != "pro" || value.Windows[0].Used != "0" {
		t.Fatalf("new default lost after restart: %+v", value)
	}
}

func TestCatalogRightsAndQuotaChanges(t *testing.T) {
	t.Run("SQLite", func(t *testing.T) { checkCatalog(t, "") })
	t.Run("PostgreSQL", func(t *testing.T) { checkCatalog(t, postgresfixture.DSN(t)) })
}

func checkCatalog(t *testing.T, dsn string) {
	ctx := t.Context()
	svc, catalog, now := newBillingFixture(t, dsn)
	save := func() {
		t.Helper()
		var err error
		catalog, err = svc.SaveCatalog(ctx, audit.Actor{}, catalog.Revision, catalog)
		if err != nil {
			t.Fatal(err)
		}
	}
	checkRights := func(tierID string, personal bool, storage int64, models ...string) {
		t.Helper()
		tier, ok, err := billing.ResolveEffectiveTier(ctx, svc.DB.Client, accountID, now.UnixMilli())
		if err != nil || ok != (tierID != "") || tier.ID != tierID || !slices.Equal(tier.Rights.ModelIDs, models) {
			t.Fatalf("effective tier = %+v, %v, %v", tier, ok, err)
		}
		rights, err := billing.ResolveRights(ctx, svc.DB.Client, accountID, now.UnixMilli())
		if err != nil || rights.PersonalAgent != personal || rights.StorageBytes != storage || !slices.Equal(rights.ModelIDs, models) {
			t.Fatalf("rights = %+v, %v", rights, err)
		}
		pred, err := billing.PersonalAgentAccounts(ctx, svc.DB.Client, now.UnixMilli())
		if err != nil {
			t.Fatal(err)
		}
		if enabled, err := svc.DB.Account.Query().Where(account.IDEQ(accountID), pred).Exist(ctx); err != nil || enabled != personal {
			t.Fatalf("scheduler rights = %v, %v", enabled, err)
		}
	}
	checkRights("", false, 0)
	catalog.Tiers = append(catalog.Tiers, billing.Tier{ID: "free", Name: "Free", BalanceOnly: true, NoExpiration: true, Rights: billing.Rights{StorageBytes: 100}})
	catalog.DefaultTierID = "free"
	catalog.Tiers[0].Rights = billing.Rights{PersonalAgent: true, StorageBytes: 500, ModelIDs: []string{"model/private"}}
	save()
	checkRights("free", false, 100)
	initial := update(t, svc, billing.AccountUpdate{Operation: "open", TierID: "pro", IdempotencyKey: "open", BalanceDelta: "1"})
	checkRights("pro", true, 500, "model/private")
	first, err := reserve(t, svc, *now)
	if err != nil {
		t.Fatal(err)
	}
	finish(t, svc, first, "3")
	inFlight, err := reserve(t, svc, *now)
	if err != nil {
		t.Fatal(err)
	}
	catalog.Tiers[1].Rights.StorageBytes = 300
	catalog.Tiers[0].Rights.StorageBytes = 200
	catalog.Tiers[0].Rights.PersonalAgent = false
	catalog.Tiers[0].Windows[0].Amount = "7"
	catalog.Tiers[0].Windows[1] = billing.QuotaWindow{ID: "daily", Name: "Daily", Period: 24 * time.Hour, Amount: "6"}
	save()
	checkRights("pro", false, 200, "model/private")
	current := overview(t, svc)
	if current.Subscription.ID != initial.Subscription.ID || len(current.Windows) != 2 || current.Windows[0].Used != "3" || current.Windows[0].Remaining != "4" || current.Windows[1].ID != "daily" || current.Windows[1].Used != "0" {
		t.Fatalf("edited windows = %+v", current.Windows)
	}
	catalog.Tiers[0].Windows = nil
	catalog.Tiers[0].BalanceOnly = true
	save()
	if charge := finish(t, svc, inFlight, "4"); charge.QuotaAmount != "4" || charge.BalanceAmount != "0" {
		t.Fatalf("late charge = %+v", charge)
	}
	if value := overview(t, svc); !value.Subscription.BalanceOnly || len(value.Windows) != 0 || value.Balance != "1" {
		t.Fatalf("balance only = %+v", value)
	}
	paid, err := reserve(t, svc, *now)
	if err != nil {
		t.Fatal(err)
	}
	finish(t, svc, paid, "1")
	catalog.Tiers[0].BalanceOnly = false
	catalog.Tiers[0].Unlimited = true
	catalog.Tiers[0].Archived = true
	catalog.Tiers[0].Rights.PersonalAgent = true
	save()
	checkRights("pro", true, 200, "model/private")
	unlimited, err := reserve(t, svc, *now)
	if err != nil {
		t.Fatal(err)
	}
	finish(t, svc, unlimited, "22")
	*now = time.UnixMilli(initial.Subscription.EndsAt)
	checkRights("free", false, 300)
	if _, err := reserve(t, svc, *now); !errors.Is(err, billing.ErrInsufficient) {
		t.Fatalf("expired allowance: %v", err)
	}
}

func TestBalanceEntriesCursors(t *testing.T) {
	t.Run("SQLite", func(t *testing.T) { checkBalanceEntries(t, "") })
	t.Run("PostgreSQL", func(t *testing.T) { checkBalanceEntries(t, postgresfixture.DSN(t)) })
}

func TestToolsShareModelQuota(t *testing.T) {
	ctx := t.Context()
	svc, _, now := newBillingFixture(t, "")
	update(t, svc, billing.AccountUpdate{IdempotencyKey: "open", Operation: "open", TierID: "pro", BalanceDelta: "1"})
	id, err := reserve(t, svc, *now)
	if err != nil {
		t.Fatal(err)
	}
	finish(t, svc, id, "9.995")
	logs := requestlog.New(svc.DB)
	for range 2 {
		call, err := logs.StartTool(ctx, svc, accountID, "web_search", "test", "Test", "deepseek", "5", 1)
		if err != nil {
			t.Fatal(err)
		}
		if err := call.Finish(ctx, 1, nil); err != nil {
			t.Fatal(err)
		}
	}
	value := overview(t, svc)
	if value.Balance != "0.995" || value.Windows[0].Remaining != "0" || value.Windows[1].Remaining != "25" {
		t.Fatalf("tool charges did not share the model quota: %+v", value)
	}
}

func checkBalanceEntries(t *testing.T, dsn string) {
	ctx := t.Context()
	svc, _, now := newBillingFixture(t, dsn)
	logs := requestlog.New(svc.DB)
	for i := range 57 {
		input := billing.AccountUpdate{IdempotencyKey: fmt.Sprintf("adjust_%d", i), BalanceDelta: "1.1"}
		update(t, svc, input)
		id, err := reserve(t, svc, *now)
		if err != nil {
			t.Fatal(err)
		}
		finish(t, svc, id, "0.1")
		call, err := logs.StartTool(ctx, svc, accountID, "document_ocr", "test", "Test", "deepseek", "1", 1)
		if err != nil {
			t.Fatal(err)
		}
		if err := call.Finish(ctx, 3, nil); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := svc.DB.RequestLog.Delete().Exec(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.DB.AuditEntry.Delete().Exec(ctx); err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	filter := billing.BalanceFilter{AccountID: accountID, From: now.UnixMilli()}
	for {
		entries, cursor, err := svc.BalanceEntries(ctx, filter)
		if err != nil {
			t.Fatal(err)
		}
		for _, e := range entries {
			key := e.ID()
			if key == "" || seen[key] || e.Reference == "" || e.BalanceAfter == "" || e.Currency != "CNY" || e.AccountID != accountID {
				t.Fatalf("missing or duplicate balance entry = %+v", e)
			}
			seen[key] = true
			if e.Kind == "model" && (e.Delta != "-0.1" || e.ModelAlias != "model") {
				t.Fatalf("incorrect debit = %+v", e)
			}
			if e.Kind == "adjustment" && e.Delta != "1.1" {
				t.Fatalf("incorrect credit = %+v", e)
			}
		}
		if cursor == "" {
			break
		}
		if entries[len(entries)-1].ID() != cursor {
			t.Fatalf("incorrect balance cursor: %s", cursor)
		}
		filter.Cursor = cursor
	}
	if len(seen) != 171 {
		t.Fatalf("mixed-source item count = %d", len(seen))
	}
	entries, cursor, err := svc.BalanceEntries(ctx, billing.BalanceFilter{Kind: "model"})
	if err != nil || len(entries) != 50 || cursor == "" || entries[0].BalanceAfter != "56.832" || entries[0].Kind != "model" {
		t.Fatalf("first debit page = %v, %s, %v", entries, cursor, err)
	}
	entries, cursor, err = svc.BalanceEntries(ctx, billing.BalanceFilter{Kind: "document_ocr"})
	if err != nil || len(entries) != 50 || cursor == "" || entries[0].BalanceAfter != "56.829" || entries[0].Quantity != 3 {
		t.Fatalf("first document page = %v, %s, %v", entries, cursor, err)
	}
	entries, cursor, err = svc.BalanceEntries(ctx, billing.BalanceFilter{Kind: "document_ocr", Cursor: cursor})
	if err != nil || len(entries) != 7 || cursor != "" || entries[6].BalanceAfter != "0.997" {
		t.Fatalf("last document page = %v, %s, %v", entries, cursor, err)
	}
	if entries, _, err := svc.BalanceEntries(ctx, billing.BalanceFilter{Until: now.UnixMilli()}); err != nil || len(entries) > 0 {
		t.Fatalf("exclusive upper bound = %v, %v", entries, err)
	}
	if _, _, err := svc.BalanceEntries(ctx, billing.BalanceFilter{Cursor: "bad"}); !errors.Is(err, billing.ErrInvalid) {
		t.Fatalf("invalid cursor: %v", err)
	}
}
