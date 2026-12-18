package entstore

import (
	"slices"
	"testing"

	"clara/internal/testutil/postgresfixture"
)

func TestMigrateLibraryBookmarks(t *testing.T) {
	t.Run("SQLite", func(t *testing.T) { checkLibraryBookmarks(t, "") })
	t.Run("PostgreSQL", func(t *testing.T) { checkLibraryBookmarks(t, postgresfixture.DSN(t)) })
}

func checkLibraryBookmarks(t *testing.T, dsn string) {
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
	check(store.Account.Create().SetID("owner").SetEmail("owner@example.test").SetPasswordHash("fixture").SetCreatedAt(1).Exec(ctx))
	check(store.Close())

	_, db, err := connect(cfg.DataRoot, dsn, false)
	check(err)
	defer db.Close()
	for _, statement := range []string{
		"ALTER TABLE files DROP COLUMN library_sort_key",
		"ALTER TABLE library_bookmarks ADD COLUMN opened_at BIGINT NOT NULL DEFAULT 0",
		"CREATE INDEX librarybookmark_account_id_opened_at ON library_bookmarks (account_id, opened_at)",
		`INSERT INTO library_bookmarks (account_id, node_id, favorite, opened_at) VALUES
			('owner', 1, TRUE, 21), ('owner', 2, FALSE, 42)`,
	} {
		_, err := db.ExecContext(ctx, statement)
		check(err)
	}

	for range 2 {
		store, err := Initialize(ctx, cfg)
		check(err)
		bookmark, err := store.LibraryBookmark.Query().Only(ctx)
		check(err)
		if !bookmark.Favorite || bookmark.NodeID != 1 || bookmark.AccountID != "owner" {
			t.Fatalf("unexpected bookmark after upgrade: %+v", bookmark)
		}
		check(store.Close())
	}
	rows, err := db.QueryContext(ctx, "SELECT library_bookmarks.*, files.library_sort_key FROM library_bookmarks, files LIMIT 0")
	check(err)
	defer rows.Close()
	columns, err := rows.Columns()
	check(err)
	if slices.Contains(columns, "opened_at") {
		t.Fatalf("unexpected opened_at column after upgrade: %v", columns)
	}
}
