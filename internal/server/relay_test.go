package server

import (
	"testing"
	"time"

	"clara/internal/config"
	v1 "clara/internal/rpc/cloud/v1"
	auth "clara/internal/selected/account/cloud"
	relay "clara/internal/selected/models/cloud"
	store "clara/internal/store/cloud"
	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"
)

func TestModelChannelEditor(t *testing.T) {
	forEachServerDatabase(t, func(t *testing.T, db *store.Store) {
		ctx := t.Context()
		app, _ := setupBackupServer(t, db, 1)
		_, admin := registerBackupAccount(t, app, "admin@channels.test")
		_, member := registerBackupAccount(t, app, "member@channels.test")
		put := func(channel *v1.ModelChannel) *v1.ModelChannel {
			t.Helper()
			response, err := app.endpoints().PutModelChannel(ctx, preferenceRequest(&v1.PutModelChannelRequest{Channel: channel}, admin))
			if err != nil {
				t.Fatal(err)
			}
			return response.Msg.Channel
		}
		channel := put(&v1.ModelChannel{
			LimitOverrides: map[string]int64{"upstream_header_timeout": int64(90 * time.Second)},
			Name:           "mixed", Endpoint: "https://example.com/v1", Enabled: true,
			Protocols: []string{"responses", "completions"}, Models: []string{"first", "second"},
			ModelProtocols: &v1.ModelChannelProtocols{Overrides: map[string]string{"first": "completions"}},
			Keys:           []*v1.ModelChannelKey{{Name: "primary", Enabled: true, Secret: new("test-key")}},
			Headers:        []*v1.ModelChannelHeader{{Name: "x-tenant", Value: new("test-tenant")}},
		})
		list, err := app.endpoints().ListModelChannels(ctx, preferenceRequest(&v1.ListModelChannelsRequest{}, admin))
		if err != nil || len(list.Msg.Channels) != 1 || !proto.Equal(list.Msg.Channels[0], channel) ||
			channel.Keys[0].Secret != nil || channel.Headers[0].Value != nil || channel.ModelProtocols.GetOverrides()["first"] != "completions" {
			t.Fatalf("unexpected channel metadata: %v", err)
		}
		if list.Msg.DefaultLimits["model_discovery_timeout"] != 0 || channel.LimitOverrides["upstream_header_timeout"] != int64(90*time.Second) {
			t.Fatal("missing channel timing settings")
		}
		channel.LimitOverrides = map[string]int64{"tool_timeout": 42}
		if _, err := app.endpoints().PutModelChannel(ctx, preferenceRequest(&v1.PutModelChannelRequest{Channel: channel}, admin)); connect.CodeOf(err) != connect.CodeInvalidArgument {
			t.Fatalf("wrong override scope: %v", err)
		}
		channel.LimitOverrides = map[string]int64{"upstream_header_timeout": 0}
		channel.ModelProtocols = nil
		channel = put(channel)
		if len(channel.LimitOverrides) != 0 {
			t.Fatalf("clearing channel timeouts: %v", channel.LimitOverrides)
		}
		if channel.ModelProtocols.GetOverrides()["first"] != "completions" {
			t.Fatal("legacy update removed the protocol override")
		}
		channel.ModelProtocols = &v1.ModelChannelProtocols{}
		if put(channel).ModelProtocols != nil {
			t.Fatal("explicit empty overrides retained the protocol")
		}

		request := &v1.RevealModelChannelValuesRequest{ChannelId: channel.Id}
		if _, err := app.endpoints().RevealModelChannelValues(ctx, preferenceRequest(request, member)); connect.CodeOf(err) != connect.CodePermissionDenied {
			t.Fatalf("non-admin reveal: %v", err)
		}
		values, err := app.endpoints().RevealModelChannelValues(ctx, preferenceRequest(request, admin))
		if err != nil || values.Header().Get("Cache-Control") != "no-store" ||
			values.Msg.Keys[channel.Keys[0].Id] != "test-key" || values.Msg.Headers["X-Tenant"] != "test-tenant" {
			t.Fatalf("unexpected channel credentials after edit: %v", err)
		}
	})
}

func TestManagedModelPricingTimeRanges(t *testing.T) {
	forEachServerDatabase(t, func(t *testing.T, db *store.Store) {
		ctx := t.Context()
		cfg := config.Env{BillingCurrency: "CNY"}
		authentication := auth.Service{DB: db, Config: cfg}
		service, err := relay.New(db, authentication, cfg, nil)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(service.Close)
		app := &Server{Context: Context{Auth: authentication, Relay: service}}
		admin := seedServerAccount(t, ctx, db, "admin@pricing-rpc.test", true)
		token, err := authentication.Issue(ctx, admin.ID)
		if err != nil {
			t.Fatal(err)
		}
		save := func(model *v1.ManagedModel) *v1.ManagedModel {
			t.Helper()
			response, err := app.endpoints().PutManagedModel(ctx, preferenceRequest(&v1.PutManagedModelRequest{Model: model}, token))
			if err != nil {
				t.Fatal(err)
			}
			return response.Msg.Model
		}

		legacy := save(&v1.ManagedModel{Id: "weekly", Price: &v1.ModelPrice{
			Input: "1", Output: "2", WeeklySchedule: &v1.WeeklyModelPriceSchedule{Rules: []*v1.WeeklyModelPriceRule{{
				Weekdays: []int32{1}, StartTime: "09:00", EndTime: "10:00", Input: "3", Output: "4",
			}}},
		}})
		rule := legacy.Price.WeeklySchedule.Rules[0]
		legacyRange := &v1.WeeklyModelPriceTimeRange{StartTime: "09:00", EndTime: "10:00"}
		if rule.StartTime != legacyRange.StartTime || rule.EndTime != legacyRange.EndTime || len(rule.TimeRanges) != 1 || !proto.Equal(rule.TimeRanges[0], legacyRange) {
			t.Fatalf("legacy time range was not mirrored in the response: %v", rule)
		}

		first := &v1.WeeklyModelPriceTimeRange{StartTime: "08:00", EndTime: "09:00"}
		second := &v1.WeeklyModelPriceTimeRange{StartTime: "16:00", EndTime: "18:00"}
		rule.TimeRanges = []*v1.WeeklyModelPriceTimeRange{first, second}
		updated := save(legacy)
		rule = updated.Price.WeeklySchedule.Rules[0]
		if rule.StartTime != "" || rule.EndTime != "" || len(rule.TimeRanges) != 2 || !proto.Equal(rule.TimeRanges[0], first) || !proto.Equal(rule.TimeRanges[1], second) {
			t.Fatalf("the new time ranges did not take precedence over the legacy fields: %v", rule)
		}
		listed, err := app.endpoints().ListManagedModels(ctx, preferenceRequest(&v1.ListManagedModelsRequest{}, token))
		if err != nil {
			t.Fatal(err)
		}
		if len(listed.Msg.Models) != 1 || !proto.Equal(listed.Msg.Models[0], updated) {
			t.Fatalf("persisted model did not retain time ranges: %v", listed.Msg)
		}
	})
}
