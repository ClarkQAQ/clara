package server

import (
	"bytes"
	"net/http"
	"testing"
	"time"

	"clara/internal/apperror"
	v1 "clara/internal/rpc/cloud/v1"
	"clara/internal/selected/admin/cloud/api"
	billing "clara/internal/selected/billing/cloud"
	"clara/internal/selected/billing/cloud/api"
	store "clara/internal/store/cloud"
	"google.golang.org/protobuf/proto"
)

func groupedCatalog(revision int64) *v1.BillingCatalog {
	return &v1.BillingCatalog{Revision: revision, DefaultTierId: "small", Plans: []*v1.SubscriptionPlan{
		{Id: "pro", Name: "Pro", Headline: "More tools", Description: "For work", Term: "monthly", Published: true,
			Notes: []*v1.SubscriptionNote{{Text: "Read", LinkText: "terms", Url: "https://example.org/terms"}},
			Tiers: []*v1.SubscriptionTier{
				{Id: "large", Label: "Large", Price: "29.000", Rights: &v1.BillingRights{PersonalAgent: true, StorageBytes: 1024, ModelIds: []string{"standard", "private"}},
					Benefits: []*v1.SubscriptionBenefit{{Icon: "bot", Text: "Personal agent"}},
					Windows:  []*v1.SubscriptionQuotaWindow{{Id: "internal", Name: "Weekly", Period: "168h", Amount: "987.65"}}},
				{Id: "small", Label: "Small", BalanceOnly: true},
			}},
		{Id: "private", Name: "Private", Term: "unlimited", Tiers: []*v1.SubscriptionTier{{Id: "lifetime", Price: "88", Unlimited: true}}},
	}}
}

func saveGroupedCatalog(t *testing.T, app *Server, token string, catalog *v1.BillingCatalog) *v1.BillingCatalog {
	t.Helper()
	resp, err := app.endpoints().UpdateBillingCatalog(t.Context(), preferenceRequest(&v1.UpdateBillingCatalogRequest{Catalog: catalog}, token))
	if err != nil {
		t.Fatal(err)
	}
	return resp.Msg.Catalog
}

func TestGroupedCatalog(t *testing.T) {
	forEachServerDatabase(t, func(t *testing.T, db *store.Store) {
		f := setupCheckout(t, db)
		legacy := billingapi.RestoredTierPlan(billing.Tier{ID: "fixed", Offers: []billing.Offer{{ID: "old", Price: "28", Duration: 720 * time.Hour}}}, true)
		if legacy.Term != "monthly" || legacy.Tiers[0].Price != "" || len(legacy.Tiers[0].Offers) != 0 {
			t.Fatalf("mapped a fixed 720-hour offer to a calendar month: %v", legacy)
		}
		catalog := saveGroupedCatalog(t, f.Server, f.adminToken, groupedCatalog(f.catalog.Revision))
		if len(catalog.Plans) != 2 || len(catalog.Plans[0].Tiers) != 2 || catalog.DefaultTierId != "small" {
			t.Fatalf("incomplete grouped catalog: %v", catalog)
		}
		large, small, life := catalog.Plans[0].Tiers[0], catalog.Plans[0].Tiers[1], catalog.Plans[1].Tiers[0]
		if large.Name != "Pro Large" || large.Price != "29" || !large.Published || len(large.Offers) != 1 ||
			large.Offers[0].Id != large.Id || large.Offers[0].Duration != "monthly" || large.Windows[0].Amount != "987.65" ||
			len(small.Offers) != 0 || !small.Rights.StorageDisabled || life.Name != "Private" || life.Offers[0].Duration != "unlimited" {
			t.Fatalf("incorrect tier projection: %v", catalog)
		}
		if again := saveGroupedCatalog(t, f.Server, f.adminToken, catalog); !proto.Equal(again, catalog) {
			t.Fatalf("catalog changed on round trip: %v", again)
		}
		public, err := f.endpoints().GetBillingCatalog(t.Context(), preferenceRequest(&v1.GetBillingCatalogRequest{}, f.buyer))
		if err != nil {
			t.Fatal(err)
		}
		view := public.Msg.Catalog
		if len(view.Plans) != 1 || view.DefaultTierId != "" || view.Plans[0].Notes[0].LinkText != "terms" ||
			view.Plans[0].Tiers[0].Benefits[0].Icon != "bot" || view.Plans[0].Tiers[0].Windows[0].Amount != "" || view.Plans[0].Tiers[0].Windows[0].Id != "" {
			t.Fatalf("unexpected public catalog: %v", view)
		}
		if value := f.overview(t); value.DefaultPlan.GetTierId() != "small" || value.Rights.PersonalAgent || !value.Rights.StorageDisabled {
			t.Fatalf("default tier acquired sibling rights: %v", value)
		}
	})
}

func TestGroupedCatalogPaymentRevision(t *testing.T) {
	forEachServerDatabase(t, func(t *testing.T, db *store.Store) {
		f := setupCheckout(t, db)
		catalog := saveGroupedCatalog(t, f.Server, f.adminToken, groupedCatalog(f.catalog.Revision))
		product := &v1.BillingPurchase{TierId: "large", OfferId: "large"}
		pending := f.place(t, f.preview(t, product, "pending"))
		preview := f.preview(t, product, "preview")
		plan := catalog.Plans[0]
		plan.Featured, plan.Name, plan.Notes[0].Text = true, "Ultra", "See"
		plan.Tiers[0].Label, plan.Tiers[0].Benefits[0].Text = "Max", "Agent"
		plan.Tiers[0], plan.Tiers[1] = plan.Tiers[1], plan.Tiers[0]
		catalog.Plans[0], catalog.Plans[1] = catalog.Plans[1], catalog.Plans[0]
		updated := saveGroupedCatalog(t, f.Server, f.adminToken, catalog)
		updated.Plans[1].Headline = "Updated"
		updated = saveGroupedCatalog(t, f.Server, f.adminToken, updated)
		if updated.Revision != catalog.Revision+2 || updated.Plans[1].Tiers[1].Name != "Ultra Max" {
			t.Fatalf("display edits or order were lost: %v", updated)
		}
		f.place(t, preview)
		paid := f.resolve(t, pending.Id, "succeeded", "succeeded")
		if value := f.overview(t); paid.TierName != "Pro Large" || value.Subscription.GetName() != "Ultra Max" || !value.Rights.PersonalAgent {
			t.Fatalf("unexpected order snapshot or current subscription: %v %v", paid, value)
		}
		renewal := f.place(t, f.preview(t, product, "renewal"))
		updated.Plans[1].Tiers[1].Price = "35"
		saveGroupedCatalog(t, f.Server, f.adminToken, updated)
		f.resolve(t, renewal.Id, "succeeded", "expired")
	})
}

func TestDefaultTierChangesPreservePayments(t *testing.T) {
	forEachServerDatabase(t, func(t *testing.T, db *store.Store) {
		f := setupCheckout(t, db)
		catalog := saveGroupedCatalog(t, f.Server, f.adminToken, groupedCatalog(f.catalog.Revision))
		product := &v1.BillingPurchase{TierId: "large", OfferId: "large"}
		pending := f.place(t, f.preview(t, product, "pending"))
		recharge := f.place(t, f.preview(t, &v1.BillingPurchase{Amount: "12"}, "recharge"))
		preview := f.preview(t, product, "preview")
		for _, id := range []string{"large", "", "small"} {
			catalog.DefaultTierId = id
			saved := saveGroupedCatalog(t, f.Server, f.adminToken, catalog)
			value := f.overview(t)
			if saved.Revision != catalog.Revision+1 || value.DefaultPlan.GetTierId() != id ||
				value.Rights.PersonalAgent != (id == "large") || value.Rights.StorageDisabled != (id != "large") {
				t.Fatalf("default %q: %v, %v", id, saved, value)
			}
			catalog = saved
		}
		if created, err := db.BillingSubscription.Query().Exist(t.Context()); err != nil || created {
			t.Fatalf("changing the default created subscriptions: %v, %v", created, err)
		}
		f.place(t, preview)
		f.resolve(t, recharge.Id, "succeeded", "succeeded")
		f.resolve(t, pending.Id, "succeeded", "succeeded")
		renew := f.place(t, f.preview(t, product, "renew"))
		catalog.DefaultTierId = ""
		catalog.Plans[0].Tiers[0].Rights.ModelIds = []string{"standard"}
		saveGroupedCatalog(t, f.Server, f.adminToken, catalog)
		f.resolve(t, renew.Id, "succeeded", "expired")
	})
}

func TestCatalogModelAccessRestart(t *testing.T) {
	forEachServerDatabase(t, func(t *testing.T, db *store.Store) {
		ctx := t.Context()
		f := setupCheckout(t, db)
		input := groupedCatalog(f.catalog.Revision)
		input.Plans[1].Archived = true
		input.Plans[1].Tiers[0].Rights = &v1.BillingRights{ModelIds: []string{"legacy"}, StorageBytes: 128}
		catalog := saveGroupedCatalog(t, f.Server, f.adminToken, input)
		row, err := db.BillingCatalog.Query().Only(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if bytes.Count(row.Settings, []byte(`"available_model_ids"`)) != 2 {
			t.Fatal("missing model lists in stored catalog")
		}
		restart := func(want *v1.BillingCatalog) {
			t.Helper()
			if err := f.endpoints().BillingService().EnsureCurrency(ctx); err != nil {
				t.Fatal(err)
			}
			resp, err := f.endpoints().GetBillingCatalog(ctx, preferenceRequest(&v1.GetBillingCatalogRequest{Admin: true}, f.adminToken))
			if err != nil || !proto.Equal(resp.Msg.Catalog, want) {
				t.Fatalf("catalog after restart = %v, %v", resp, err)
			}
			row, err := db.BillingCatalog.Query().Only(ctx)
			if err != nil || bytes.Contains(row.Settings, []byte(`"model_ids"`)) {
				t.Fatalf("legacy model IDs stayed in storage: %v", err)
			}
		}
		restart(catalog)
		catalog.Plans[0].Tiers[0].Rights.ModelIds = []string{"standard"}
		catalog.Plans[1].Tiers[0].Rights.ModelIds = []string{"private"}
		restart(saveGroupedCatalog(t, f.Server, f.adminToken, catalog))
	})
}

func TestGroupedCatalogBackup(t *testing.T) {
	forEachServerDatabase(t, func(t *testing.T, db *store.Store) {
		app, handler := setupBackupServer(t, db, 3)
		_, token := registerBackupAccount(t, app, "admin@catalog-backup.test")
		catalog := saveGroupedCatalog(t, app, token, groupedCatalog(0))
		catalog.Plans[0].Headline = "Edited"
		catalog = saveGroupedCatalog(t, app, token, catalog)
		export := backupPost(t, handler, "export", token, "application/json", []byte(`{"sections":["billing_catalog"]}`))
		if export.Code != http.StatusOK || bytes.Contains(export.Body.Bytes(), []byte("payment_revision")) ||
			!bytes.Contains(export.Body.Bytes(), []byte(`"available_model_ids"`)) || bytes.Contains(export.Body.Bytes(), []byte(`"model_ids"`)) {
			t.Fatalf("unexpected export: %d %s", export.Code, export.Body)
		}
		preview := func(data []byte) adminapi.BackupPreview {
			t.Helper()
			return readBackupTestPreview(t, backupUploadRequest(t, handler, "preview", token, data, nil, true, ""), http.StatusOK, "")
		}
		if unchanged := preview(export.Body.Bytes()); unchanged.Sections[0].Skipped != 1 {
			t.Fatalf("export would change the catalog: %+v", unchanged)
		}
		saveGroupedCatalog(t, app, token, &v1.BillingCatalog{Revision: catalog.Revision})
		catalog.Revision += 2
		data := export.Body.Bytes()
		fingerprint := preview(data).Fingerprint
		result := backupUploadRequest(t, handler, "import", token, data, []string{adminapi.BackupCatalog}, true, fingerprint)
		readBackupTestPreview(t, result, http.StatusOK, "")

		removed := bytes.ReplaceAll(data, []byte(`"available_model_ids"`), []byte(`"model_ids"`))
		for _, path := range []string{"preview", "import"} {
			response := backupUploadRequest(t, handler, path, token, removed, []string{adminapi.BackupCatalog}, true, fingerprint)
			if response.Code != http.StatusBadRequest || response.Header().Get(apperror.HTTPCodeHeader) != "backup_invalid_file" {
				t.Fatalf("removed model access field in %s: %d, %s", path, response.Code, response.Body)
			}
		}
		current, err := app.endpoints().GetBillingCatalog(t.Context(), preferenceRequest(&v1.GetBillingCatalogRequest{Admin: true}, token))
		if err != nil || !proto.Equal(catalog, current.Msg.Catalog) {
			t.Fatalf("unexpected catalog on restore: %v, %v", current, err)
		}
	})
}
