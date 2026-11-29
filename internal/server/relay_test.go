package server

import (
	"testing"
	"time"

	"clara-cloud/internal/auth"
	"clara-cloud/internal/config"
	"clara-cloud/internal/db/entstore"
	"clara-cloud/internal/relay"
	v1 "clara-cloud/internal/rpc/clara/v1"
	"google.golang.org/protobuf/proto"
)

func TestManagedModelPricingTimeRanges(t *testing.T) {
	forEachServerDatabase(t, func(t *testing.T, store *entstore.Store) {
		ctx := t.Context()
		cfg := config.Env{BillingCurrency: "CNY", SessionTTL: time.Hour}
		authentication := auth.Service{DB: store, Config: cfg}
		service, err := relay.New(store, authentication, cfg, nil)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(service.Close)
		app := &Server{Auth: authentication, Relay: service}
		admin := seedServerAccount(t, ctx, store, "admin@pricing-rpc.test", true)
		token, err := authentication.Issue(ctx, admin.ID)
		if err != nil {
			t.Fatal(err)
		}
		save := func(model *v1.ManagedModel) *v1.ManagedModel {
			t.Helper()
			response, err := app.PutManagedModel(ctx, preferenceRequest(&v1.PutManagedModelRequest{Model: model}, token))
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
		listed, err := app.ListManagedModels(ctx, preferenceRequest(&v1.ListManagedModelsRequest{}, token))
		if err != nil {
			t.Fatal(err)
		}
		if len(listed.Msg.Models) != 1 || !proto.Equal(listed.Msg.Models[0], updated) {
			t.Fatalf("persisted model did not retain time ranges: %v", listed.Msg)
		}
	})
}
