package blob

import (
	"errors"
	"testing"
	"time"

	"clara/internal/selected/audit/cloud"
	"clara/internal/selected/billing/cloud"
	"clara/internal/testutil/billingfixture"
)

func TestStorageEntitlementPerAccount(t *testing.T) {
	ctx := t.Context()
	store, db := newTestLibrary(t)
	write := func(owner, body string) error {
		return store.Write(ctx, owner, "/data", []byte(body), 0600, true, true)
	}
	if err := write("one", "x"); !errors.Is(err, ErrQuota) {
		t.Fatalf("write before catalog initialization: %v", err)
	}
	catalog := billing.Service{DB: db}
	settings := billingfixture.Settings(4)
	settings.Tiers = append(settings.Tiers, billing.Tier{ID: "large", Name: "Large", NoExpiration: true, Unlimited: true, Rights: billing.Rights{StorageBytes: 8}})
	if _, err := catalog.SaveCatalog(ctx, audit.Actor{}, 0, settings); err != nil {
		t.Fatal(err)
	}
	sub, err := db.BillingSubscription.Create().SetAccountID("one").SetTierID("large").SetTierName("Large").
		SetStartsAt(1).SetEndsAt(0).SetDefaultDurationMs(0).SetUnlimited(true).Save(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := write("one", "12345678"); err != nil {
		t.Fatal(err)
	}
	if err := write("two", "1234"); err != nil {
		t.Fatal(err)
	}
	if err := write("two", "12345"); !errors.Is(err, ErrQuota) {
		t.Fatalf("unsubscribed write: %v", err)
	}
	if err := db.BillingSubscription.UpdateOneID(sub.ID).SetEndsAt(time.Now().UnixMilli()).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	if data, err := store.Read(ctx, "one", "/data"); err != nil || string(data) != "12345678" {
		t.Fatalf("read over quota = %q, %v", data, err)
	}
	if err := write("one", "123456"); err != nil {
		t.Fatalf("shrinking an over-quota file: %v", err)
	}
	if err := write("one", "1234567"); !errors.Is(err, ErrQuota) {
		t.Fatalf("growing an over-quota file: %v", err)
	}
}

func TestDisabledStorageAllowsNonGrowingChanges(t *testing.T) {
	ctx := t.Context()
	store, db := newTestLibrary(t)
	settings := billingfixture.Enable(t, db, 0)
	write := func(body string) error {
		return store.Write(ctx, "one", "/data", []byte(body), 0600, false, true)
	}
	if err := write("1234"); err != nil {
		t.Fatal(err)
	}
	catalog := billing.Service{DB: db}
	settings.Tiers[0].Rights.StorageDisabled = true
	settings, err := catalog.SaveCatalog(ctx, audit.Actor{}, settings.Revision, settings)
	if err != nil {
		t.Fatal(err)
	}
	if err := write("12345"); !errors.Is(err, ErrQuota) {
		t.Fatalf("growing a file without storage: %v", err)
	}
	settings.DefaultTierID = ""
	if _, err := catalog.SaveCatalog(ctx, audit.Actor{}, settings.Revision, settings); err != nil {
		t.Fatal(err)
	}
	if err := write("abcd"); err != nil {
		t.Fatal(err)
	}
	if err := write("ab"); err != nil {
		t.Fatal(err)
	}
	if err := store.Copy(ctx, "one", "/data", "/copy"); !errors.Is(err, ErrQuota) {
		t.Fatalf("copy without a default tier: %v", err)
	}
	if err := store.Remove(ctx, "one", "/data", false); err != nil {
		t.Fatal(err)
	}
	if used, err := store.Usage(ctx, "one"); err != nil || used != 2 {
		t.Fatalf("trash usage = %d, %v", used, err)
	}
	items, err := store.ListTrash(ctx, "one", "", 1)
	if err != nil || len(items) != 1 {
		t.Fatalf("trash = %+v, %v", items, err)
	}
	if err := store.RestoreTrash(ctx, "one", items[0].ID); err != nil {
		t.Fatal(err)
	}
	if data, err := store.Read(ctx, "one", "/data"); err != nil || string(data) != "ab" {
		t.Fatalf("restored file = %q, %v", data, err)
	}
}
