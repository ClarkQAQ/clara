package billingfixture

import (
	"testing"

	"clara/internal/selected/audit/cloud"
	"clara/internal/selected/billing/cloud"
	store "clara/internal/store/cloud"
)

func Settings(quota int64) billing.Settings {
	tier := billing.Tier{
		ID: "fixture", Name: "Fixture", NoExpiration: true, BalanceOnly: true,
		Rights: billing.Rights{PersonalAgent: true, StorageBytes: quota},
	}
	return billing.Settings{DefaultTierID: tier.ID, Tiers: []billing.Tier{tier}}
}

func Enable(t testing.TB, db *store.Store, quota int64) billing.Settings {
	t.Helper()
	settings, err := (billing.Service{DB: db}).SaveCatalog(t.Context(), audit.Actor{}, 0, Settings(quota))
	if err != nil {
		t.Fatal(err)
	}
	return settings
}
