package agenttest

import (
	"context"
	"log/slog"
	"testing"

	"clara/ent/cloud/accountpreference"
	"clara/internal/config"
	"clara/internal/selected/agent/cloud"
	"clara/internal/selected/agent/cloud/demo"
	"clara/internal/selected/storage/cloud"
	store "clara/internal/store/cloud"
	"clara/internal/testutil"
	"clara/internal/testutil/billingfixture"
)

func New(t testing.TB) *agent.Service {
	t.Helper()
	return TestServiceAt(t, t.TempDir())
}

func TestServiceAt(t testing.TB, root string) *agent.Service {
	t.Helper()
	ctx := context.Background()
	cfg := config.Env{DataRoot: root, BlobBackend: "localfs", MaxFileBytes: 1 << 20}
	database, err := testutil.Open(ctx, cfg.DataRoot)
	if err != nil {
		t.Fatal(err)
	}
	return TestServiceWithDatabase(t, database, cfg)
}

func TestServiceWithDatabase(t testing.TB, database *store.Store, cfg config.Env) *agent.Service {
	t.Helper()
	ctx := t.Context()
	t.Cleanup(func() { database.Close() })
	billingfixture.Enable(t, database, 0)
	for _, account := range []string{"one", "two"} {
		if err := testutil.Account(ctx, database, account, account+"@test.local"); err != nil {
			t.Fatal(err)
		}
		if err := database.AccountPreference.Create().SetAccountID(account).SetComposer([]byte(`{"defaultPlanMode":false}`)).
			OnConflictColumns(accountpreference.FieldAccountID).Ignore().Exec(ctx); err != nil {
			t.Fatal(err)
		}
	}
	store, err := blob.New(ctx, database, cfg)
	if err != nil {
		t.Fatal(err)
	}
	return agent.New(database, store, nil, demo.Fixture{}, 2, slog.Default())
}
