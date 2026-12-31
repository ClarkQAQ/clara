package server

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"

	v1 "clara/internal/rpc/cloud/v1"
	toolchannel "clara/internal/selected/channels/cloud/tools"
	store "clara/internal/store/cloud"
	"connectrpc.com/connect"
	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"google.golang.org/protobuf/proto"
)

func TestMCPChannelRights(t *testing.T) {
	forEachServerDatabase(t, func(t *testing.T, db *store.Store) {
		ctx := t.Context()
		app, _ := setupBackupServer(t, db, 7)
		_, admin := registerBackupAccount(t, app, "admin@example.test")
		user, token := registerBackupAccount(t, app, "member@example.test")
		svc, err := app.endpoints().ToolChannelService()
		if err != nil {
			t.Fatal(err)
		}
		if err := svc.Wallet.EnsureCurrency(ctx); err != nil {
			t.Fatal(err)
		}

		upstream := sdk.NewServer(&sdk.Implementation{Name: "maps", Version: "1"}, &sdk.ServerOptions{PageSize: 1})
		for _, name := range []string{"route", "weather"} {
			sdk.AddTool(upstream, &sdk.Tool{Name: name, Annotations: &sdk.ToolAnnotations{ReadOnlyHint: true}}, func(context.Context, *sdk.CallToolRequest, struct{}) (*sdk.CallToolResult, any, error) {
				t.Error("discovery ran a tool")
				return nil, nil, nil
			})
		}
		handler := sdk.NewStreamableHTTPHandler(func(*http.Request) *sdk.Server { return upstream }, nil)
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get("X-Token") != "mcp-credential" || r.URL.RequestURI() != "/mcp/?region=cn" {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			handler.ServeHTTP(w, r)
		}))
		defer server.Close()
		draft := &v1.ToolChannel{Kind: "mcp", Provider: "mcp", Name: "地图", Enabled: true, Endpoint: server.URL + "/mcp/?region=cn", Price: "5", McpTransport: "streamable_http", McpHeaders: &v1.MCPHeaders{Values: map[string]string{"X-Token": "mcp-credential"}}}
		discover := func(c *v1.ToolChannel, actor string, testOnly bool) ([]*v1.MCPTool, error) {
			res, err := app.endpoints().DiscoverMCPTools(ctx, preferenceRequest(&v1.DiscoverMCPToolsRequest{Channel: c, TestOnly: testOnly}, actor))
			if err != nil {
				return nil, err
			}
			return res.Msg.Tools, nil
		}
		if _, err := discover(draft, token, false); connect.CodeOf(err) != connect.CodePermissionDenied {
			t.Fatal(err)
		}
		if tools, err := discover(draft, admin, true); err != nil || len(tools) != 0 {
			t.Fatal(tools, err)
		}
		draft.McpTools, err = discover(draft, admin, false)
		if err != nil || len(draft.McpTools) != 2 || draft.McpTools[0].Name != "route" || !draft.McpTools[0].ReadOnly || !draft.McpTools[1].Enabled {
			t.Fatal(draft.McpTools, err)
		}
		if n, err := db.ToolChannel.Query().Count(ctx); err != nil || n != 0 {
			t.Fatal("discovery published draft", n, err)
		}
		draft.McpTools[0].Price = "20"
		draft.McpTools[1].Price = "0"
		draft.McpTools[1].Enabled = false
		put := func(c *v1.ToolChannel) *v1.ToolChannel {
			t.Helper()
			res, err := app.endpoints().PutToolChannel(ctx, preferenceRequest(&v1.PutToolChannelRequest{Channel: c}, admin))
			if err != nil {
				t.Fatal(err)
			}
			if res.Msg.Channel.McpHeaders != nil || res.Msg.Channel.Secret != nil {
				t.Fatal("credential returned")
			}
			return res.Msg.Channel
		}
		a := put(draft)
		row, err := db.ToolChannel.Get(ctx, a.Id)
		if err != nil || !a.HasSecret || bytes.Contains(row.Credentials, []byte("mcp-credential")) || bytes.Contains(row.Config, []byte("mcp-credential")) {
			t.Fatal("credential storage", err)
		}
		if items, err := discover(a, admin, false); err != nil || len(items) != 2 {
			t.Fatal(items, err)
		}
		before := proto.CloneOf(a)
		a.Name = "城市地图"
		a = put(a)
		if _, err := discover(before, admin, false); connect.CodeOf(err) != connect.CodeAborted {
			t.Fatal(err)
		}
		if a.McpTools[0].Price != "20" || a.McpTools[1].Price != "0" || a.McpTools[1].Enabled {
			t.Fatal(a.McpTools)
		}
		a.McpTools[0].Price = ""
		a = put(a)
		draft.Name = "交通"
		b := put(draft)
		check := func(names ...string) {
			t.Helper()
			overview, err := app.endpoints().GetMyBillingOverview(ctx, preferenceRequest(&v1.GetMyBillingOverviewRequest{}, token))
			if err != nil {
				t.Fatal(err)
			}
			r := overview.Msg.Overview.Rights
			if r.GetAllMcpServices() || len(r.GetMcpChannelIds()) != 0 || !slices.Equal(r.GetMcpServiceNames(), names) {
				t.Fatalf("rights %v, want %v", r, names)
			}
			_, channels, err := svc.AvailableForRun(ctx, user.ID)
			if err != nil || len(channels) != len(names) {
				t.Fatalf("catalog %v %v", channels, err)
			}
			for i, c := range channels {
				if c.Name != names[i] || c.Secret != "" || len(c.MCPTools) != 5 || c.MCPTools[0].Name != "route" {
					t.Fatalf("channel %+v", c)
				}
				for index, name := range []string{"list_resources", "read_resource", "list_prompts", "get_prompt"} {
					helper := c.MCPTools[index+1]
					if helper.Name != name || helper.Operation != name || !helper.ReadOnly {
						t.Fatalf("wrong helper: %+v", helper)
					}
				}
			}
		}
		check()
		free := &v1.SubscriptionTier{Id: "free", BalanceOnly: true, Rights: &v1.BillingRights{}}
		paid := &v1.SubscriptionTier{Id: "paid", Unlimited: true, Rights: &v1.BillingRights{AllMcpServices: true}}
		cat := &v1.BillingCatalog{DefaultTierId: "free", Plans: []*v1.SubscriptionPlan{
			{Id: "free", Name: "Free", Term: "unlimited", Tiers: []*v1.SubscriptionTier{free}},
			{Id: "paid", Name: "Paid", Term: "monthly", Tiers: []*v1.SubscriptionTier{paid}},
		}}
		save := func() {
			t.Helper()
			res, err := app.endpoints().UpdateBillingCatalog(ctx, preferenceRequest(&v1.UpdateBillingCatalogRequest{Catalog: cat}, admin))
			if err != nil {
				t.Fatal(err)
			}
			cat.Revision = res.Msg.Catalog.Revision
		}
		save()
		check()
		free.Rights.McpChannelIds = []string{a.Id, b.Id}
		save()
		check(a.Name, b.Name)
		terms, err := svc.Wallet.Catalog(ctx)
		if err != nil {
			t.Fatal(err)
		}
		slices.Reverse(free.Rights.McpChannelIds)
		save()
		if updated, err := svc.Wallet.Catalog(ctx); err != nil || terms.PaymentRevision() != updated.PaymentRevision() {
			t.Fatal("payment terms changed", err)
		}
		draft.Name = "天气"
		c := put(draft)
		check(a.Name, b.Name)
		if _, _, err := svc.ResolveMCP(ctx, user.ID, c.Id, "route"); !errors.Is(err, toolchannel.ErrUnavailable) {
			t.Fatal(err)
		}
		if _, tool, err := svc.ResolveMCP(ctx, user.ID, a.Id, "route"); err != nil || tool.Price != "" {
			t.Fatal(tool, err)
		}
		if _, _, err := svc.ResolveMCP(ctx, user.ID, a.Id, "weather"); !errors.Is(err, toolchannel.ErrUnavailable) {
			t.Fatal(err)
		}
		if _, err := app.endpoints().DeleteToolChannel(ctx, preferenceRequest(&v1.DeleteToolChannelRequest{Id: a.Id, Revision: a.Revision}, admin)); connect.CodeOf(err) != connect.CodeFailedPrecondition {
			t.Fatal(err)
		}
		if _, err := app.endpoints().UpdateAccountBilling(ctx, preferenceRequest(&v1.UpdateAccountBillingRequest{AccountId: user.ID, IdempotencyKey: "open-mcp", Operation: "open", TierId: "paid"}, admin)); err != nil {
			t.Fatal(err)
		}
		check(a.Name, b.Name, c.Name)
		b.Enabled = false
		b = put(b)
		check(a.Name, c.Name)
		b.Enabled = true
		b = put(b)
		cat.Plans[1].Archived = true
		save()
		check(a.Name, b.Name, c.Name)
		if _, err := db.BillingSubscription.Update().SetEndsAt(1).Save(ctx); err != nil {
			t.Fatal(err)
		}
		check(a.Name, b.Name)
		a.McpHeaders = &v1.MCPHeaders{}
		a = put(a)
		if a.HasSecret {
			t.Fatal("headers persisted after clear")
		}
		if _, err := discover(a, admin, false); connect.CodeOf(err) != connect.CodeUnavailable {
			t.Fatal(err)
		}
		if n, err := db.RequestLog.Query().Count(ctx); err != nil || n != 0 {
			t.Fatal("discovery charged", n, err)
		}
	})
}
