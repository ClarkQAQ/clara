package entstore

import (
	"slices"
	"testing"

	"clara/internal/testutil/postgresfixture"
)

func TestMigrateSearchBodyColumns(t *testing.T) {
	t.Run("SQLite", func(t *testing.T) { checkSearchBodyColumns(t, "") })
	t.Run("PostgreSQL", func(t *testing.T) { checkSearchBodyColumns(t, postgresfixture.DSN(t)) })
}

func checkSearchBodyColumns(t *testing.T, dsn string) {
	ctx := t.Context()
	cfg := Config{DataRoot: t.TempDir(), DatabaseURL: dsn}
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	store, err := Initialize(ctx, cfg)
	check(err)
	check(store.Close())
	_, db, err := connect(cfg.DataRoot, dsn, false)
	check(err)
	defer db.Close()
	for _, statement := range []string{
		"ALTER TABLE installations DROP COLUMN metadata_search_migrated",
		"ALTER TABLE index_documents ADD COLUMN body TEXT NOT NULL",
		"ALTER TABLE index_documents ADD COLUMN search_body TEXT NOT NULL",
		"ALTER TABLE wiki_search_documents ADD COLUMN body TEXT NOT NULL",
	} {
		_, err := db.ExecContext(ctx, statement)
		check(err)
	}
	for range 2 {
		store, err := InitializeServer(ctx, cfg)
		check(err)
		check(store.Close())
	}
	for _, table := range []string{"index_documents", "wiki_search_documents"} {
		rows, err := db.QueryContext(ctx, "SELECT * FROM "+table+" LIMIT 0")
		check(err)
		columns, err := rows.Columns()
		rows.Close()
		check(err)
		if slices.Contains(columns, "body") || slices.Contains(columns, "search_body") {
			t.Fatalf("legacy search columns on %s: %v", table, columns)
		}
	}
}
