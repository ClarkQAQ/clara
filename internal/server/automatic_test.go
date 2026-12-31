package server

import (
	"testing"

	v1 "clara/internal/rpc/cloud/v1"
	store "clara/internal/store/cloud"
	"connectrpc.com/connect"
)

func TestAutomaticPreferencesRPC(t *testing.T) {
	forEachServerDatabase(t, func(t *testing.T, db *store.Store) {
		ctx := t.Context()
		f := setupCheckout(t, db)
		set := func(section string, prefs *v1.BillingPreferences) *v1.BillingPreferences {
			t.Helper()
			req := &v1.UpdateBillingPreferencesRequest{Section: section, Preferences: prefs}
			res, err := f.endpoints().UpdateBillingPreferences(ctx, preferenceRequest(req, f.buyer))
			if err != nil {
				t.Fatal(err)
			}
			return res.Msg.Preferences
		}
		set("debug", &v1.BillingPreferences{DebugResult: "failed"})
		set("topup", &v1.BillingPreferences{AutoTopup: true, Threshold: "10", Target: "15", DebugResult: "succeeded"})
		if err := f.endpoints().BillingService().Reconcile(ctx); err != nil {
			t.Fatal(err)
		}
		prefs := set("debug", &v1.BillingPreferences{DebugResult: "succeeded"})
		if prefs.TopupStatus != "failed" || prefs.Target != "15" || prefs.DebugResult != "succeeded" || f.overview(t).Balance != "0" {
			t.Fatal(prefs)
		}
		if prefs := set("topup", &v1.BillingPreferences{}); prefs.TopupStatus != "" || prefs.Target != "" {
			t.Fatal(prefs)
		}
		req := &v1.UpdateBillingPreferencesRequest{Section: "unknown", Preferences: prefs}
		if _, err := f.endpoints().UpdateBillingPreferences(ctx, preferenceRequest(req, f.buyer)); connect.CodeOf(err) != connect.CodeInvalidArgument {
			t.Fatal(err)
		}
	})
}
