package server

import (
	"bytes"
	"errors"
	"testing"

	"clara/internal/db/entstore"
	v1 "clara/internal/rpc/cloud/v1"
	"clara/internal/toolchannel"
	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"
)

func TestToolChannelRouting(t *testing.T) {
	forEachServerDatabase(t, func(t *testing.T, db *entstore.Store) {
		ctx := t.Context()
		app, _ := setupBackupServer(t, db, 7)
		owner, admin := registerBackupAccount(t, app, "tool-admin@example.test")
		account, token := registerBackupAccount(t, app, "tool-member@example.test")
		svc, err := app.toolChannelService()
		if err != nil {
			t.Fatal(err)
		}
		if err := svc.Wallet.EnsureCurrency(ctx); err != nil {
			t.Fatal(err)
		}
		if _, err := app.ListToolChannels(ctx, preferenceRequest(&v1.ListToolChannelsRequest{}, token)); connect.CodeOf(err) != connect.CodePermissionDenied {
			t.Fatal(err)
		}
		put := func(c *v1.ToolChannel) *v1.ToolChannel {
			t.Helper()
			r, err := app.PutToolChannel(ctx, preferenceRequest(&v1.PutToolChannelRequest{Channel: c}, admin))
			if err != nil {
				t.Fatal(err)
			}
			if r.Msg.Channel.Secret != nil || !r.Msg.Channel.HasSecret {
				t.Fatal("channel credential projection")
			}
			return r.Msg.Channel
		}
		create := func(name, key string) *v1.ToolChannel {
			return put(&v1.ToolChannel{Name: name, Provider: "deepseek", Kind: "search", Secret: proto.String(key), Price: "5", FetchPrice: "2", Enabled: true, FetchEnabled: true})
		}
		a := create("A", "channel-a-secret")
		b := create("B", "channel-b-secret")
		asr := put(&v1.ToolChannel{Name: "Transcribe", Provider: "deepseek", Kind: "asr", Secret: proto.String("asr-secret"), Price: "3", Enabled: true})
		if _, err := svc.Resolve(ctx, account.ID, toolchannel.ASR); !errors.Is(err, toolchannel.ErrUnavailable) {
			t.Fatalf("unassigned ASR: %v", err)
		}
		if a.Id == b.Id {
			t.Fatal("instances share ID")
		}
		row, err := db.ToolChannel.Get(ctx, a.Id)
		if err != nil || bytes.Contains(row.Config, []byte("channel-a-secret")) || bytes.Contains(row.Credentials, []byte("channel-a-secret")) {
			t.Fatal("plaintext credential")
		}
		before := proto.CloneOf(a)
		a.Name = "renamed"
		a = put(a)
		if _, err := app.PutToolChannel(ctx, preferenceRequest(&v1.PutToolChannelRequest{Channel: before}, admin)); connect.CodeOf(err) != connect.CodeAborted {
			t.Fatalf("stale update: %v", err)
		}
		change := func(cat *v1.BillingCatalog) (*v1.BillingCatalog, error) {
			r, err := app.UpdateBillingCatalog(ctx, preferenceRequest(&v1.UpdateBillingCatalogRequest{Catalog: cat}, admin))
			if err != nil {
				return nil, err
			}
			return r.Msg.Catalog, nil
		}
		free := &v1.SubscriptionTier{Id: "free", Name: "Free", DefaultDuration: "unlimited", BalanceOnly: true, Rights: &v1.BillingRights{Document: &v1.ToolRight{ChannelId: a.Id}}}
		catalog := &v1.BillingCatalog{DefaultTierId: free.Id, Tiers: []*v1.SubscriptionTier{free}}
		if _, err := change(catalog); connect.CodeOf(err) != connect.CodeInvalidArgument {
			t.Fatalf("wrong feature: %v", err)
		}
		free.Rights = &v1.BillingRights{Search: &v1.ToolRight{ChannelId: a.Id}, Asr: &v1.ToolRight{ChannelId: asr.Id}}
		tier := &v1.SubscriptionTier{Id: "paid", Name: "Paid", DefaultDuration: "24h", Unlimited: true, Rights: &v1.BillingRights{Search: &v1.ToolRight{ChannelId: b.Id}, Asr: &v1.ToolRight{ChannelId: asr.Id}}}
		catalog.Tiers = []*v1.SubscriptionTier{tier, free}
		catalog, err = change(catalog)
		if err != nil {
			t.Fatal(err)
		}
		check := func(account, expected, key string) {
			t.Helper()
			c, err := svc.Resolve(ctx, account, toolchannel.Search)
			if expected == "" {
				if !errors.Is(err, toolchannel.ErrUnavailable) {
					t.Fatalf("expected disabled, got %v", err)
				}
				return
			}
			if err != nil || c.ID != expected || c.Secret != key || !c.FetchEnabled {
				t.Fatalf("channel = %s, %v", c.ID, err)
			}
		}
		check(account.ID, a.Id, "channel-a-secret")
		update := func(op, tierID string) {
			_, err := app.UpdateAccountBilling(ctx, preferenceRequest(&v1.UpdateAccountBillingRequest{AccountId: account.ID, IdempotencyKey: "tool-test-" + op, Operation: op, TierId: tierID}, admin))
			if err != nil {
				t.Fatal(err)
			}
		}
		update("open", "paid")
		check(owner.ID, a.Id, "channel-a-secret")
		check(account.ID, b.Id, "channel-b-secret")
		if c, err := svc.Resolve(ctx, account.ID, toolchannel.ASR); err != nil || c.ID != asr.Id || c.Secret != "asr-secret" {
			t.Fatalf("selected ASR channel = %s, %v", c.ID, err)
		}
		if available, err := svc.Available(ctx, account.ID); err != nil || available[toolchannel.ASR].ID != asr.Id || available[toolchannel.ASR].Secret != "" {
			t.Fatalf("unexpected ASR discovery: %v", err)
		}
		user, err := app.GetMyBillingOverview(ctx, preferenceRequest(&v1.GetMyBillingOverviewRequest{}, token))
		if err != nil || !user.Msg.Overview.Rights.Search.Enabled || user.Msg.Overview.Rights.Search.ChannelId != "" ||
			!user.Msg.Overview.Rights.Asr.Enabled || user.Msg.Overview.Rights.Asr.ChannelId != "" {
			t.Fatalf("account view %v, %v", user, err)
		}
		remove := func(c *v1.ToolChannel) error {
			_, err := app.DeleteToolChannel(ctx, preferenceRequest(&v1.DeleteToolChannelRequest{Id: c.Id, Revision: c.Revision}, admin))
			return err
		}
		if err := remove(b); connect.CodeOf(err) != connect.CodeFailedPrecondition {
			t.Fatalf("referenced channel: %v", err)
		}
		if err := remove(asr); connect.CodeOf(err) != connect.CodeFailedPrecondition {
			t.Fatalf("referenced ASR channel: %v", err)
		}
		b.Enabled = false
		b = put(b)
		check(account.ID, "", "")
		disabled, err := app.GetAccountBilling(ctx, preferenceRequest(&v1.GetAccountBillingRequest{AccountId: account.ID}, admin))
		if err != nil || disabled.Msg.Overview.Billing.Rights.Search.Enabled {
			t.Fatalf("disabled channel in account view: %v, %v", disabled, err)
		}
		b.Secret = proto.String("")
		cleared, err := app.PutToolChannel(ctx, preferenceRequest(&v1.PutToolChannelRequest{Channel: b}, admin))
		if err != nil || cleared.Msg.Channel.HasSecret {
			t.Fatalf("clear saved secret: %v", err)
		}
		b = cleared.Msg.Channel
		b.Enabled = true
		if _, err := app.PutToolChannel(ctx, preferenceRequest(&v1.PutToolChannelRequest{Channel: b}, admin)); connect.CodeOf(err) != connect.CodeInvalidArgument {
			t.Fatalf("enable channel without key: %v", err)
		}
		catalog.Tiers[0].Rights.Search = &v1.ToolRight{ChannelId: a.Id}
		catalog.Tiers[0].Rights.Asr = &v1.ToolRight{}
		catalog, err = change(catalog)
		if err != nil {
			t.Fatal(err)
		}
		check(account.ID, a.Id, "channel-a-secret")
		if _, err := svc.Resolve(ctx, account.ID, toolchannel.ASR); !errors.Is(err, toolchannel.ErrUnavailable) {
			t.Fatalf("explicitly disabled ASR: %v", err)
		}
		reloaded, err := app.GetBillingCatalog(ctx, preferenceRequest(&v1.GetBillingCatalogRequest{Admin: true}, admin))
		if err != nil || !proto.Equal(reloaded.Msg.Catalog.Tiers[0].Rights.Asr, &v1.ToolRight{}) {
			t.Fatalf("disabled ASR did not persist: %v, %v", reloaded, err)
		}
		if err := remove(b); err != nil {
			t.Fatal(err)
		}
		catalog.Tiers[0].Rights.Search = nil
		if _, err := change(catalog); err != nil {
			t.Fatal(err)
		}
		check(account.ID, "", "")
		update("end", "")
		check(account.ID, a.Id, "channel-a-secret")
		if c, err := svc.Resolve(ctx, account.ID, toolchannel.ASR); err != nil || c.ID != asr.Id {
			t.Fatalf("default ASR after subscription ended: %s, %v", c.ID, err)
		}
	})
}
