package server

import (
	"bytes"
	"errors"
	"testing"
	"time"

	v1 "clara/internal/rpc/cloud/v1"
	"clara/internal/selected/channels/cloud/api"
	toolchannel "clara/internal/selected/channels/cloud/tools"
	store "clara/internal/store/cloud"
	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"
)

func TestToolChannelRouting(t *testing.T) {
	forEachServerDatabase(t, func(t *testing.T, db *store.Store) {
		ctx := t.Context()
		app, _ := setupBackupServer(t, db, 7)
		owner, admin := registerBackupAccount(t, app, "tool-admin@example.test")
		account, token := registerBackupAccount(t, app, "tool-member@example.test")
		svc, err := app.endpoints().ToolChannelService()
		if err != nil {
			t.Fatal(err)
		}
		if err := svc.Wallet.EnsureCurrency(ctx); err != nil {
			t.Fatal(err)
		}
		if _, err := app.endpoints().ListToolChannels(ctx, preferenceRequest(&v1.ListToolChannelsRequest{}, token)); connect.CodeOf(err) != connect.CodePermissionDenied {
			t.Fatal(err)
		}
		put := func(c *v1.ToolChannel) *v1.ToolChannel {
			t.Helper()
			r, err := app.endpoints().PutToolChannel(ctx, preferenceRequest(&v1.PutToolChannelRequest{Channel: c}, admin))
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
		if _, err := app.endpoints().PutToolChannel(ctx, preferenceRequest(&v1.PutToolChannelRequest{Channel: before}, admin)); connect.CodeOf(err) != connect.CodeAborted {
			t.Fatalf("stale update: %v", err)
		}
		change := func(cat *v1.BillingCatalog) (*v1.BillingCatalog, error) {
			r, err := app.endpoints().UpdateBillingCatalog(ctx, preferenceRequest(&v1.UpdateBillingCatalogRequest{Catalog: cat}, admin))
			if err != nil {
				return nil, err
			}
			return r.Msg.Catalog, nil
		}
		free := &v1.SubscriptionTier{Id: "free", BalanceOnly: true, Rights: &v1.BillingRights{Document: &v1.ToolRight{ChannelId: a.Id}}}
		freePlan := &v1.SubscriptionPlan{Id: "free", Name: "Free", Term: "unlimited", Tiers: []*v1.SubscriptionTier{free}}
		catalog := &v1.BillingCatalog{DefaultTierId: free.Id, Plans: []*v1.SubscriptionPlan{freePlan}}
		if _, err := change(catalog); connect.CodeOf(err) != connect.CodeInvalidArgument {
			t.Fatalf("wrong feature: %v", err)
		}
		free.Rights = &v1.BillingRights{Search: &v1.ToolRight{ChannelId: a.Id}, Asr: &v1.ToolRight{ChannelId: asr.Id}}
		tier := &v1.SubscriptionTier{Id: "paid", Unlimited: true, Rights: &v1.BillingRights{Search: &v1.ToolRight{ChannelId: b.Id}, Asr: &v1.ToolRight{ChannelId: asr.Id}}}
		catalog.Plans = []*v1.SubscriptionPlan{{Id: "paid", Name: "Paid", Term: "monthly", Tiers: []*v1.SubscriptionTier{tier}}, freePlan}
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
			_, err := app.endpoints().UpdateAccountBilling(ctx, preferenceRequest(&v1.UpdateAccountBillingRequest{AccountId: account.ID, IdempotencyKey: "tool-test-" + op, Operation: op, TierId: tierID}, admin))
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
		user, err := app.endpoints().GetMyBillingOverview(ctx, preferenceRequest(&v1.GetMyBillingOverviewRequest{}, token))
		if err != nil || !user.Msg.Overview.Rights.Search.Enabled || user.Msg.Overview.Rights.Search.ChannelId != "" ||
			!user.Msg.Overview.Rights.Asr.Enabled || user.Msg.Overview.Rights.Asr.ChannelId != "" {
			t.Fatalf("account view %v, %v", user, err)
		}
		remove := func(c *v1.ToolChannel) error {
			_, err := app.endpoints().DeleteToolChannel(ctx, preferenceRequest(&v1.DeleteToolChannelRequest{Id: c.Id, Revision: c.Revision}, admin))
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
		disabled, err := app.endpoints().GetAccountBilling(ctx, preferenceRequest(&v1.GetAccountBillingRequest{AccountId: account.ID}, admin))
		if err != nil || disabled.Msg.Overview.Billing.Rights.Search.Enabled {
			t.Fatalf("disabled channel in account view: %v, %v", disabled, err)
		}
		b.Secret = proto.String("")
		cleared, err := app.endpoints().PutToolChannel(ctx, preferenceRequest(&v1.PutToolChannelRequest{Channel: b}, admin))
		if err != nil || cleared.Msg.Channel.HasSecret {
			t.Fatalf("clear saved secret: %v", err)
		}
		b = cleared.Msg.Channel
		b.Enabled = true
		if _, err := app.endpoints().PutToolChannel(ctx, preferenceRequest(&v1.PutToolChannelRequest{Channel: b}, admin)); connect.CodeOf(err) != connect.CodeInvalidArgument {
			t.Fatalf("enable channel without key: %v", err)
		}
		catalog.Plans[0].Tiers[0].Rights.Search = &v1.ToolRight{ChannelId: a.Id}
		catalog.Plans[0].Tiers[0].Rights.Asr = &v1.ToolRight{}
		catalog, err = change(catalog)
		if err != nil {
			t.Fatal(err)
		}
		check(account.ID, a.Id, "channel-a-secret")
		if _, err := svc.Resolve(ctx, account.ID, toolchannel.ASR); !errors.Is(err, toolchannel.ErrUnavailable) {
			t.Fatalf("explicitly disabled ASR: %v", err)
		}
		reloaded, err := app.endpoints().GetBillingCatalog(ctx, preferenceRequest(&v1.GetBillingCatalogRequest{Admin: true}, admin))
		if err != nil || !proto.Equal(reloaded.Msg.Catalog.Plans[0].Tiers[0].Rights.Asr, &v1.ToolRight{}) {
			t.Fatalf("disabled ASR did not persist: %v, %v", reloaded, err)
		}
		if err := remove(b); err != nil {
			t.Fatal(err)
		}
		catalog.Plans[0].Tiers[0].Rights.Search = nil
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

func TestProcessingLimitEditors(t *testing.T) {
	forEachServerDatabase(t, func(t *testing.T, db *store.Store) {
		ctx := t.Context()
		app, _ := setupBackupServer(t, db, 1)
		_, admin := registerBackupAccount(t, app, "limits-admin@example.test")
		runtime, err := app.endpoints().GetRuntimeSettings(ctx, preferenceRequest(&v1.GetRuntimeSettingsRequest{}, admin))
		if err != nil {
			t.Fatal(err)
		}
		tools, err := app.endpoints().ListToolChannels(ctx, preferenceRequest(&v1.ListToolChannelsRequest{}, admin))
		if err != nil {
			t.Fatal(err)
		}
		models, err := app.endpoints().ListManagedModels(ctx, preferenceRequest(&v1.ListManagedModelsRequest{}, admin))
		if err != nil {
			t.Fatal(err)
		}
		if tools.Msg.DefaultLimits["speech_bytes"] != 16000 || models.Msg.DefaultLimits["input_images"] != 32 || runtime.Msg.Settings.DefaultLimits["image_pixels"] != 32000000 {
			t.Fatal("missing editor defaults")
		}
		for key, value := range map[string]int64{
			"reserve_tokens": 16384, "background_tokens": 32768, "keep_recent_tokens": 20000,
		} {
			if runtime.Msg.Settings.DefaultLimits[key] != value || models.Msg.DefaultLimits[key] != value {
				t.Fatalf("missing model default %s", key)
			}
		}
		overrides := map[string]int64{
			"background_tokens": 0,
			"http_timeout":      int64(90 * time.Second),
		}
		updated, err := app.endpoints().UpdateRuntimeSettings(ctx, preferenceRequest(&v1.UpdateRuntimeSettingsRequest{
			Revision: runtime.Msg.Settings.Revision,
			Group: &v1.UpdateRuntimeSettingsRequest_Patch{Patch: &v1.RuntimeSettingsPatch{
				LimitOverrides: overrides,
			}},
		}, admin))
		if err != nil {
			t.Fatal(err)
		}
		models, err = app.endpoints().ListManagedModels(ctx, preferenceRequest(&v1.ListManagedModelsRequest{}, admin))
		if err != nil {
			t.Fatal(err)
		}
		for _, values := range []map[string]int64{updated.Msg.Settings.LimitOverrides, updated.Msg.Settings.EffectiveLimits} {
			for key, want := range overrides {
				if n, ok := values[key]; !ok || n != want {
					t.Fatalf("missing %s = %d in %v", key, want, values)
				}
			}
		}
		if models.Msg.DefaultLimits["upstream_header_timeout"] != int64(10*time.Minute) || models.Msg.DefaultLimits["upstream_idle_timeout"] != int64(10*time.Minute) {
			t.Fatal(models.Msg.DefaultLimits)
		}
		for _, key := range []string{"upstream_idle_timeout", "upstream_header_timeout", "ocr_timeout", "title_timeout", "input_images", "image_output_pixels", "image_edge", "web_results", "web_query_runes", "ocr_pages", "speech_bytes", "asr_bytes", "asr_seconds", "question_count", "question_options"} {
			if _, ok := runtime.Msg.Settings.DefaultLimits[key]; ok {
				t.Fatalf("still a deployment setting: %q", key)
			}
		}
		_, err = app.endpoints().UpdateRuntimeSettings(ctx, preferenceRequest(&v1.UpdateRuntimeSettingsRequest{
			Revision: updated.Msg.Settings.Revision,
			Group: &v1.UpdateRuntimeSettingsRequest_Patch{Patch: &v1.RuntimeSettingsPatch{
				LimitOverrides: map[string]int64{"tool_timeout": int64(22 * time.Minute)},
			}},
		}, admin))
		if err != nil {
			t.Fatal(err)
		}
		tools, err = app.endpoints().ListToolChannels(ctx, preferenceRequest(&v1.ListToolChannelsRequest{}, admin))
		if err != nil || tools.Msg.DefaultLimits["web_timeout"] != int64(22*time.Minute) || tools.Msg.DefaultLimits["ocr_timeout"] != int64(22*time.Minute) {
			t.Fatalf("channel defaults did not follow the system settings: %v, %v", tools, err)
		}
		search := &v1.ToolChannel{Kind: "search", Name: "one", Provider: "deepseek"}
		put := func(values map[string]int64) (*v1.ToolChannel, error) {
			search.LimitOverrides = values
			result, err := app.endpoints().PutToolChannel(ctx, preferenceRequest(&v1.PutToolChannelRequest{Channel: search}, admin))
			if err != nil {
				return nil, err
			}
			return result.Msg.Channel, nil
		}
		for _, bad := range []map[string]int64{{"web_results": -1}, {"ocr_pages": 2}, {"input_images": 9}, {"web_timeout": -1}, {"mcp_timeout": 5}} {
			if _, err := put(bad); connect.CodeOf(err) != connect.CodeInvalidArgument {
				t.Fatalf("invalid search settings %v: %v", bad, err)
			}
		}
		search, err = put(map[string]int64{"web_results": 77})
		if err != nil || search.LimitOverrides["web_results"] != 77 {
			t.Fatalf("save = %v, %v", search, err)
		}
		search, err = put(map[string]int64{"web_results": 0})
		if err != nil || len(search.LimitOverrides) != 0 {
			t.Fatalf("reset = %v, %v", search, err)
		}
		model := &v1.ManagedModel{Id: "test"}
		for _, bad := range []map[string]int64{{"image_edge": -1}, {"asr_seconds": 2}} {
			model.LimitOverrides = bad
			if _, err := app.endpoints().PutManagedModel(ctx, preferenceRequest(&v1.PutManagedModelRequest{Model: model}, admin)); connect.CodeOf(err) != connect.CodeInvalidArgument {
				t.Fatalf("invalid image settings %v: %v", bad, err)
			}
		}
		for _, n := range []int64{39, 0} {
			model.LimitOverrides = map[string]int64{"input_images": n}
			created, err := app.endpoints().PutManagedModel(ctx, preferenceRequest(&v1.PutManagedModelRequest{Model: model}, admin))
			if err != nil || created.Msg.Model.LimitOverrides["input_images"] != n || n == 0 && len(created.Msg.Model.LimitOverrides) != 0 {
				t.Fatalf("model image count %d: %+v %v", n, created, err)
			}
			model = created.Msg.Model
		}
		for _, n := range []int64{24000, 0, -1} {
			model.LimitOverrides = map[string]int64{"keep_recent_tokens": n}
			created, err := app.endpoints().PutManagedModel(ctx, preferenceRequest(&v1.PutManagedModelRequest{Model: model}, admin))
			if err != nil {
				t.Fatal(err)
			}
			model = created.Msg.Model
			if value, ok := model.LimitOverrides["keep_recent_tokens"]; ok != (n >= 0) || ok && value != n {
				t.Fatalf("model retention %d: %v", n, model.LimitOverrides)
			}
		}
		for _, values := range []map[string]int64{
			{"upstream_header_timeout": int64(5 * time.Minute), "upstream_idle_timeout": int64(30 * time.Second)},
			{"upstream_header_timeout": 0, "upstream_idle_timeout": int64(30 * time.Second)},
			{"upstream_header_timeout": 0, "upstream_idle_timeout": 0},
		} {
			model.LimitOverrides = values
			if _, err := app.endpoints().PutManagedModel(ctx, preferenceRequest(&v1.PutManagedModelRequest{Model: model}, admin)); err != nil {
				t.Fatal(err)
			}
			models, err := app.endpoints().ListManagedModels(ctx, preferenceRequest(&v1.ListManagedModelsRequest{}, admin))
			if err != nil || len(models.Msg.Models) != 1 {
				t.Fatalf("read model timeouts: %v, %v", models, err)
			}
			model = models.Msg.Models[0]
			for key, want := range values {
				if value, ok := model.LimitOverrides[key]; ok != (want > 0) || value != want {
					t.Fatalf("model timeout %s = %d: %v", key, want, model.LimitOverrides)
				}
			}
		}
	})
}

func TestToolChannelSpeechTimeoutRPC(t *testing.T) {
	for _, tc := range []struct {
		voice     string
		overrides map[string]int64
		want      time.Duration
	}{
		{"", nil, 0},
		{"10m", nil, 0},
		{"10m", map[string]int64{"speech_timeout": int64(10 * time.Minute)}, 10 * time.Minute},
		{"90s", nil, 90 * time.Second},
		{"90s", map[string]int64{"speech_timeout": int64(time.Hour)}, time.Hour},
		{"90s", map[string]int64{"speech_timeout": 0}, 0},
	} {
		msg := &v1.ToolChannel{Kind: toolchannel.Speech, Voice: &v1.RuntimeSpeechSettings{RequestTimeout: tc.voice}, LimitOverrides: tc.overrides}
		ch, err := channelsapi.ParseToolChannel(msg)
		if err != nil || ch.Limits.SpeechTimeout != tc.want || ch.Voice.RequestTimeout != 0 {
			t.Fatalf("speech timeout %+v: %+v, %v", tc, ch.Limits, err)
		}
		out := channelsapi.AsToolChannel(ch)
		if out.LimitOverrides["speech_timeout"] != int64(tc.want) || tc.want == 0 && out.Voice.RequestTimeout != "" {
			t.Fatalf("unexpected timeout projection: %v", out)
		}
	}
}
