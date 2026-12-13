package blob

import (
	"errors"
	"testing"
	"time"

	"clara/internal/audit"
	"clara/internal/billing"
)

func TestStorageEntitlementPerAccount(t *testing.T) {
	ctx := t.Context()
	store, db := testLibrary(t, 1)
	if quota, err := store.StorageQuotaBytes(ctx, "one"); err != nil || quota != 1 {
		t.Fatalf("unconfigured quota = %d, %v", quota, err)
	}
	catalog := billing.Service{DB: db}
	if _, err := catalog.SaveCatalog(ctx, audit.Actor{}, 0, billing.Settings{
		Base:  billing.Rights{StorageBytes: 4},
		Tiers: []billing.Tier{{ID: "large", Name: "Large", NoExpiration: true, Unlimited: true, Rights: billing.Rights{StorageBytes: 8}}},
	}); err != nil {
		t.Fatal(err)
	}
	sub, err := db.BillingSubscription.Create().SetAccountID("one").SetTierID("large").SetTierName("Large").
		SetStartsAt(1).SetEndsAt(0).SetDefaultDurationMs(0).SetUnlimited(true).Save(ctx)
	if err != nil {
		t.Fatal(err)
	}
	write := func(owner, body string) error {
		return store.Write(ctx, owner, "/data", []byte(body), 0600, true, true)
	}
	if err := write("one", "12345678"); err != nil {
		t.Fatal(err)
	}
	if err := write("two", "12345"); !errors.Is(err, ErrQuota) {
		t.Fatalf("unsubscribed write: %v", err)
	}
	if err := db.BillingSubscription.UpdateOneID(sub.ID).SetEndsAt(time.Now().UnixMilli()).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	if quota, err := store.StorageQuotaBytes(ctx, "one"); err != nil || quota != 4 {
		t.Fatalf("expired quota = %d, %v", quota, err)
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
