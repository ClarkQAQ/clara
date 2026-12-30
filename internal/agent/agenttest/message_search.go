package agenttest

import (
	"testing"

	store "clara/internal/store/cloud"
	"clara/internal/testutil"
	"clara/internal/testutil/postgresfixture"
)

func OpenAgentFeatureTestStore(t *testing.T, backend string) *store.Store {
	t.Helper()
	ctx := t.Context()
	root := t.TempDir()
	var db *store.Store
	var err error
	if backend == "postgres" {
		db, err = store.Initialize(ctx, store.Config{DataRoot: root, DatabaseURL: postgresfixture.DSN(t)})
	} else {
		db, err = testutil.Open(ctx, root)
	}
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return db
}
