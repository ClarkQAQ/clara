package server

import (
	"strings"
	"testing"
	"time"

	"clara/internal/config"
	v1 "clara/internal/rpc/cloud/v1"
	auth "clara/internal/selected/account/cloud"
	"clara/internal/selected/containers/cloud/control"
	"clara/internal/selected/containers/cloud/spec"
	requestlog "clara/internal/selected/observability/cloud"
	"clara/internal/selected/observability/cloud/api"
	runtimesettings "clara/internal/selected/settings/cloud"
	store "clara/internal/store/cloud"
	"clara/internal/testutil"
	"connectrpc.com/connect"
	"google.golang.org/protobuf/encoding/protojson"
)

func TestMyRequestLogsScopesRowsAndStatistics(t *testing.T) {
	forEachServerDatabase(t, func(t *testing.T, db *store.Store) {
		ctx := t.Context()
		app := &Server{Context: Context{Auth: auth.Service{DB: db}}}
		member := seedServerAccount(t, ctx, db, "member@my-logs.test", false)
		other := seedServerAccount(t, ctx, db, "other@my-logs.test", false)
		token, err := app.Auth.Issue(ctx, member.ID)
		if err != nil {
			t.Fatal(err)
		}
		started := time.Now().Add(-time.Second).UnixMilli()
		for _, record := range []struct {
			account, alias, protocol string
			finished                 bool
		}{
			{member.ID, "visible-agent", "agent", true},
			{member.ID, "visible-api", "responses.websocket", true},
			{member.ID, "visible-running", "responses", false},
			{other.ID, "other-history", "agent", true},
			{other.ID, "other-running", "responses", false},
		} {
			create := db.RequestLog.Create().SetAccountID(record.account).SetAlias(record.alias).
				SetProtocol(record.protocol).SetCreatedAt(started).SetState("running").
				SetPriceName("private-price").SetAmount("5.5").SetBillingCurrency("CNY").
				SetUpstream([]byte(`{"model":"private-upstream"}`))
			if record.finished {
				create.SetFinishedAt(started + 2).SetState("succeeded").SetBalanceAmount("0.125").
					SetTokens(30).SetUsage([]byte(`{"input_tokens":20,"output_tokens":10,"cached_tokens":5}`))
			}
			if err := create.Exec(ctx); err != nil {
				t.Fatal(err)
			}
		}
		request := &v1.ListMyRequestLogsRequest{Timezone: "UTC"}
		result, err := app.endpoints().ListMyRequestLogs(ctx, preferenceRequest(request, token))
		if err != nil {
			t.Fatal(err)
		}
		log := result.Msg
		if len(log.Running) != 1 || log.Running[0].Alias != "visible-running" || len(log.Entries) != 2 ||
			log.Stats.Count != 2 || log.Stats.Tokens != 60 || log.Entries[0].Source != "api" || log.Entries[1].Source != "agent" {
			t.Fatalf("unexpected self log: %v", log)
		}
		if debit := log.Entries[0].GetBalanceAmount(); debit != "0.125" || log.Entries[0].GetInputTokens() != 20 || log.Entries[0].GetCacheHitRate() != 0.25 {
			t.Fatalf("unexpected usage or wallet charge: %v", log.Entries[0])
		}
		body, err := protojson.Marshal(log)
		if err != nil {
			t.Fatal(err)
		}
		for _, secret := range []string{"other-history", "other-running", "private-price", "private-upstream", "5.5"} {
			if strings.Contains(string(body), secret) {
				t.Fatalf("self request log exposed %s", secret)
			}
		}
		history, err := app.endpoints().ListMyRequestLogs(ctx, preferenceRequest(&v1.ListMyRequestLogsRequest{
			Before: log.Entries[0].Sequence, HistoryOnly: true,
		}, token))
		if err != nil || history.Msg.Stats != nil || len(history.Msg.Running) != 0 ||
			len(history.Msg.Entries) != 1 || history.Msg.Entries[0].Sequence != log.Entries[1].Sequence {
			t.Fatalf("unexpected history page: %v %v", history, err)
		}
		request.Filter = &v1.MyRequestLogFilter{Source: "agent"}
		filtered, err := app.endpoints().ListMyRequestLogs(ctx, preferenceRequest(request, token))
		if err != nil || filtered.Msg.Stats.Count != 1 || len(filtered.Msg.Running) != 0 || len(filtered.Msg.Entries) != 1 {
			t.Fatalf("source filtering: %v %v", filtered, err)
		}
		if _, err := app.endpoints().ListRequestLogs(ctx, preferenceRequest(&v1.ListRequestLogsRequest{}, token)); connect.CodeOf(err) != connect.CodePermissionDenied {
			t.Fatalf("member accessed administrator request logs: %v", err)
		}
	})
}

func TestToolRequestBillingProjection(t *testing.T) {
	forEachServerDatabase(t, func(t *testing.T, db *store.Store) {
		ctx := t.Context()
		app := &Server{Context: Context{Auth: auth.Service{DB: db, Config: config.Env{BillingCurrency: "CNY"}}}}
		member := seedServerAccount(t, ctx, db, "tools@my-logs.test", false)
		token, err := app.Auth.Issue(ctx, member.ID)
		if err != nil {
			t.Fatal(err)
		}
		if err := db.Account.UpdateOneID(member.ID).SetBillingBalance("1").Exec(ctx); err != nil {
			t.Fatal(err)
		}
		logs := requestlog.New(db)
		call, err := logs.StartTool(ctx, app.endpoints().BillingService(), member.ID, "document_ocr", "id", "Private instance", "deepseek", "1.5", 2)
		if err != nil {
			t.Fatal(err)
		}
		if err := call.Finish(ctx, 2, nil); err != nil {
			t.Fatal(err)
		}
		request := &v1.ListMyRequestLogsRequest{Filter: &v1.MyRequestLogFilter{Source: "tool", Kind: "document_ocr"}}
		result, err := app.endpoints().ListMyRequestLogs(ctx, preferenceRequest(request, token))
		if err != nil || len(result.Msg.Entries) != 1 || result.Msg.Stats.Tokens != 0 {
			t.Fatalf("tool requests = %v, %v", result, err)
		}
		entry := result.Msg.Entries[0]
		if entry.Kind != "document_ocr" || entry.Source != "tool" || entry.GetQuantity() != 2 || entry.Alias != "" || entry.GetBalanceAmount() != "0.003" {
			t.Fatalf("account projection = %v", entry)
		}
		snapshot, err := logs.Snapshot(ctx, observabilityapi.RequestFilter(&v1.LogFilter{Kind: "document_ocr"}), 0)
		if err != nil || len(snapshot.Entries) != 1 {
			t.Fatalf("admin snapshot = %v, %v", snapshot, err)
		}
		admin := observabilityapi.AsRequest(snapshot.Entries[0], nil)
		if admin.GetQuantity() != 2 || admin.GetAmount() != "0.003" || admin.GetUpstream().GetChannelName() != "Private instance" {
			t.Fatalf("admin projection = %v", admin)
		}
		items, err := app.endpoints().ListBalanceEntries(ctx, preferenceRequest(&v1.ListBalanceEntriesRequest{Kind: "document_ocr"}, token))
		if err != nil || len(items.Msg.Entries) != 1 || items.Msg.Entries[0].Id == "" || items.Msg.Entries[0].Quantity != 2 || items.Msg.Entries[0].Delta != "-0.003" {
			t.Fatalf("balance projection = %v, %v", items, err)
		}
	})
}

func TestAccountBillingProjectionAndAuthorization(t *testing.T) {
	forEachServerDatabase(t, func(t *testing.T, db *store.Store) {
		ctx := t.Context()
		settings, err := runtimesettings.Open(ctx, db)
		if err != nil {
			t.Fatal(err)
		}
		app := &Server{Context: Context{Auth: auth.Service{DB: db, Settings: settings, Config: config.Env{BillingCurrency: "CNY"}}}}
		if err := app.endpoints().BillingService().EnsureCurrency(ctx); err != nil {
			t.Fatal(err)
		}
		admin := seedServerAccount(t, ctx, db, "admin@billing-rpc.test", true)
		member := seedServerAccount(t, ctx, db, "member@billing-rpc.test", false)
		adminToken, err := app.Auth.Issue(ctx, admin.ID)
		if err != nil {
			t.Fatal(err)
		}
		memberToken, err := app.Auth.Issue(ctx, member.ID)
		if err != nil {
			t.Fatal(err)
		}
		if err := control.New(db).Apply(ctx, func(st *spec.State) error {
			st.Nodes["private-node"] = &spec.Node{ID: "private-node"}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		patch := &v1.UpdateBillingCatalogRequest{Catalog: &v1.BillingCatalog{
			DefaultTierId: "standard",
			Plans: []*v1.SubscriptionPlan{{Id: "standard", Name: "Standard", Term: "monthly", Published: true, Tiers: []*v1.SubscriptionTier{{
				ContainersJson: `{"count":2,"nodeIds":["private-node"],"cpus":1,"memoryMiB":512,"diskMiB":1024,"command":"custom","script":"private-command"}`,
				Id:             "standard", Price: "10", Rights: &v1.BillingRights{StorageBytes: 256, ModelIds: []string{"private-model"}},
				Windows: []*v1.SubscriptionQuotaWindow{{Id: "weekly", Name: "Weekly", Period: "168h", Amount: "12.345"}},
			}}}},
		}}
		result, err := app.endpoints().UpdateBillingCatalog(ctx, preferenceRequest(patch, adminToken))
		if err != nil || result.Msg.Catalog.Currency != "CNY" {
			t.Fatalf("save tiers: %v, %v", result, err)
		}
		if _, err := app.endpoints().UpdateBillingCatalog(ctx, preferenceRequest(patch, adminToken)); connect.CodeOf(err) != connect.CodeAborted {
			t.Fatalf("stale catalog edit: %v", err)
		}
		if _, err := app.endpoints().GetBillingCatalog(ctx, preferenceRequest(&v1.GetBillingCatalogRequest{Admin: true}, memberToken)); connect.CodeOf(err) != connect.CodePermissionDenied {
			t.Fatalf("member accessed admin catalog: %v", err)
		}
		public, err := app.endpoints().GetBillingCatalog(ctx, preferenceRequest(&v1.GetBillingCatalogRequest{}, memberToken))
		if err != nil || len(public.Msg.Catalog.Plans) != 1 || len(public.Msg.Catalog.Plans[0].Tiers) != 1 || public.Msg.Catalog.DefaultTierId != "" {
			t.Fatalf("public catalog: %v %v", public, err)
		}
		item := public.Msg.Catalog.Plans[0].Tiers[0]
		private := result.Msg.Catalog.Plans[0].Tiers[0].ContainersJson
		if !strings.Contains(private, "private-command") || !strings.Contains(private, "private-node") || item.ContainersJson != `{"count":2,"cpus":1,"memoryMiB":512,"diskMiB":1024}` {
			t.Fatalf("container policy projection: %s", item.ContainersJson)
		}
		if item.Windows[0].Amount != "" || item.Windows[0].Id != "" || item.Rights.StorageBytes != 256 || item.Rights.PersonalAgent {
			t.Fatalf("public rights or quota projection: %v", item)
		}
		update := &v1.UpdateAccountBillingRequest{
			AccountId: member.ID, IdempotencyKey: "test-open-billing", Operation: "open", TierId: "standard", BalanceDelta: "7.5",
		}
		if _, err := app.endpoints().UpdateAccountBilling(ctx, preferenceRequest(update, memberToken)); connect.CodeOf(err) != connect.CodePermissionDenied {
			t.Fatalf("member updated billing: %v", err)
		}
		if _, err := app.endpoints().UpdateAccountBilling(ctx, preferenceRequest(update, adminToken)); err != nil {
			t.Fatal(err)
		}
		resultAdmin, err := app.endpoints().UpdateAccountBilling(ctx, preferenceRequest(update, adminToken))
		if err != nil || resultAdmin.Msg.Overview.Billing.Balance != "7.5" || resultAdmin.Msg.Overview.Windows[0].Amount != "12.345" {
			t.Fatalf("administrator billing after replay: %v, %v", resultAdmin, err)
		}
		resultMember, err := app.endpoints().GetMyBillingOverview(ctx, preferenceRequest(&v1.GetMyBillingOverviewRequest{}, memberToken))
		if err != nil || resultMember.Msg.Overview.Balance != "7.5" || resultMember.Msg.Overview.ContainersJson != item.ContainersJson || !resultMember.Msg.Overview.Subscription.Active ||
			resultMember.Msg.Overview.Subscription.Windows[0].RemainingPercent != 100 {
			t.Fatalf("member billing: %v, %v", resultMember, err)
		}
		entries, err := app.endpoints().ListBalanceEntries(ctx, preferenceRequest(&v1.ListBalanceEntriesRequest{AccountId: admin.ID}, memberToken))
		if err != nil || len(entries.Msg.Entries) != 1 || entries.Msg.Entries[0].AccountId != member.ID || entries.Msg.Entries[0].BalanceAfter != "7.5" {
			t.Fatalf("member balance history: %v, %v", entries, err)
		}
		if _, err := app.endpoints().ListBalanceEntries(ctx, preferenceRequest(&v1.ListBalanceEntriesRequest{Admin: true}, memberToken)); connect.CodeOf(err) != connect.CodePermissionDenied {
			t.Fatalf("member read admin history: %v", err)
		}
		body, err := protojson.Marshal(resultMember.Msg)
		if err != nil || strings.Contains(string(body), "12.345") {
			t.Fatalf("member received quota amount: %s, %v", body, err)
		}
	})
}

func TestDefaultSubscriptionCatalog(t *testing.T) {
	forEachServerDatabase(t, func(t *testing.T, db *store.Store) {
		ctx := t.Context()
		settings, err := runtimesettings.Open(ctx, db)
		if err != nil {
			t.Fatal(err)
		}
		app := &Server{Context: Context{Auth: auth.Service{DB: db, Settings: settings, Config: config.Env{BillingCurrency: "CNY", SecretsConfigKey: testutil.SecretsConfigKey}}}}
		admin, err := app.endpoints().Register(ctx, connect.NewRequest(&v1.RegisterRequest{Email: "admin@default-billing.test", Password: "fixture-password"}))
		if err != nil {
			t.Fatal(err)
		}
		var revision int64
		save := func(value *v1.BillingCatalog) (*connect.Response[v1.UpdateBillingCatalogResponse], error) {
			value.Revision = revision
			return app.endpoints().UpdateBillingCatalog(ctx, preferenceRequest(&v1.UpdateBillingCatalogRequest{Catalog: value}, admin.Msg.Token))
		}
		if _, err := save(&v1.BillingCatalog{DefaultTierId: "missing"}); connect.CodeOf(err) != connect.CodeInvalidArgument {
			t.Fatalf("dangling default: %v", err)
		} else {
			requireErrorDetail(t, err, "billing_default_tier_not_found")
		}
		tier := &v1.SubscriptionTier{Id: "standard", Windows: []*v1.SubscriptionQuotaWindow{
			{Id: "weekly", Name: "Weekly", Period: "168h", Amount: "12.345"},
		}}
		plan := &v1.SubscriptionPlan{Id: "standard", Name: "Standard", Term: "0s", Tiers: []*v1.SubscriptionTier{tier}}
		billing := &v1.BillingCatalog{DefaultTierId: tier.Id, Plans: []*v1.SubscriptionPlan{plan}}
		if _, err := save(billing); connect.CodeOf(err) != connect.CodeInvalidArgument {
			t.Fatalf("invalid finite duration: %v", err)
		}
		plan.Term = "unlimited"
		saved, err := save(billing)
		if err != nil {
			t.Fatal(err)
		}
		revision = saved.Msg.Catalog.Revision
		app.Auth.Settings, err = runtimesettings.Open(ctx, db)
		if err != nil {
			t.Fatal(err)
		}
		read, err := app.endpoints().GetBillingCatalog(ctx, preferenceRequest(&v1.GetBillingCatalogRequest{Admin: true}, admin.Msg.Token))
		if err != nil {
			t.Fatal(err)
		}
		configured := read.Msg.Catalog
		if configured.DefaultTierId != tier.Id || configured.Plans[0].Tiers[0].DefaultDuration != "unlimited" || configured.Plans[0].Tiers[0].Unlimited ||
			!configured.Plans[0].Tiers[0].Rights.StorageDisabled {
			t.Fatalf("unexpected settings: %v", configured)
		}
		owner := admin.Msg.Account.Id
		call, err := requestlog.New(db).StartTool(ctx, app.endpoints().BillingService(), owner, "web_search", "test", "Test", "deepseek", "5", 1)
		if err != nil {
			t.Fatal(err)
		}
		if err := call.Finish(ctx, 1, nil); err != nil {
			t.Fatal(err)
		}
		list, err := app.endpoints().ListAccounts(ctx, preferenceRequest(&v1.ListAccountsRequest{IncludeBilling: true}, admin.Msg.Token))
		if err != nil || list.Msg.Billing[owner].GetDefaultPlan().GetTierId() != tier.Id || list.Msg.Billing[owner].Subscription != nil {
			t.Fatalf("default quota ledger appeared as a subscription: %v, %v", list, err)
		}
		detail, err := app.endpoints().GetAccountBilling(ctx, preferenceRequest(&v1.GetAccountBillingRequest{AccountId: owner}, admin.Msg.Token))
		if err != nil || detail.Msg.Overview.SubscriptionId != 0 || len(detail.Msg.Overview.Windows) != 1 || detail.Msg.Overview.Windows[0].Used != "0.005" {
			t.Fatalf("default usage in account detail: %v, %v", detail, err)
		}
		register := func(name string) (string, *v1.BillingSubscription) {
			t.Helper()
			registered, err := app.endpoints().Register(ctx, connect.NewRequest(&v1.RegisterRequest{Email: name + "@default-billing.test", Password: "fixture-password"}))
			if err != nil {
				t.Fatal(err)
			}
			result, err := app.endpoints().GetMyBillingOverview(ctx, preferenceRequest(&v1.GetMyBillingOverviewRequest{}, registered.Msg.Token))
			if err != nil {
				t.Fatal(err)
			}
			if result.Msg.Overview.Subscription != nil {
				t.Fatal("registration opened a subscription")
			}
			return registered.Msg.Token, result.Msg.Overview.DefaultPlan
		}
		memberToken, sub := register("member")
		if !sub.GetActive() || sub.EndsAt != 0 || sub.Unlimited || len(sub.Windows) != 1 || sub.Windows[0].ResetsAt <= sub.StartsAt {
			t.Fatalf("unexpected default plan: %v", sub)
		}
		if _, err := save(&v1.BillingCatalog{Plans: []*v1.SubscriptionPlan{plan}}); err != nil {
			t.Fatal(err)
		}
		if _, sub := register("after-clear"); sub != nil {
			t.Fatalf("unexpected subscription after clearing the default: %v", sub)
		}
		after, err := app.endpoints().GetMyBillingOverview(ctx, preferenceRequest(&v1.GetMyBillingOverviewRequest{}, memberToken))
		if err != nil || after.Msg.Overview.DefaultPlan != nil || after.Msg.Overview.Subscription != nil || !after.Msg.Overview.Rights.StorageDisabled {
			t.Fatalf("clearing the default did not revoke fallback rights: %v, %v", after, err)
		}
	})
}
