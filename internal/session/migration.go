package session

import (
	"context"
	"database/sql"
	"fmt"

	"clara/internal/session/internal/ent"
	entmigrate "clara/internal/session/internal/ent/migrate"
	entsession "clara/internal/session/internal/ent/session"

	"ariga.io/atlas/sql/schema"
	entschema "entgo.io/ent/dialect/sql/schema"
)

func migrate(ctx context.Context, db *sql.DB, client *ent.Client) error {
	var journal string
	if err := db.QueryRowContext(ctx, "PRAGMA journal_mode = WAL").Scan(&journal); err != nil {
		return err
	}
	if journal != "wal" {
		return fmt.Errorf("expected WAL journal mode, got %q", journal)
	}

	var legacy bool
	if err := db.QueryRowContext(ctx, `SELECT EXISTS (
		SELECT 1 FROM sqlite_schema WHERE type = 'table' AND name = 'goose_db_version'
	)`).Scan(&legacy); err != nil {
		return err
	}
	if legacy {
		const legacySchemaVersion = 1
		var version int64
		if err := db.QueryRowContext(ctx, "SELECT COALESCE(MAX(version_id), 0) FROM goose_db_version").Scan(&version); err != nil {
			return err
		}
		if version > legacySchemaVersion {
			return fmt.Errorf("schema version %d exceeds supported version %d", version, legacySchemaVersion)
		}
	}
	// Atlas mutates table definitions during migration.
	tables, err := entschema.CopyTables(entmigrate.Tables)
	if err != nil {
		return err
	}
	return entmigrate.Create(ctx, client.Schema, tables, entschema.WithDiffHook(sessionIndexOrder))
}

func sessionIndexOrder(next entschema.Differ) entschema.Differ {
	return entschema.DiffFunc(func(current, desired *schema.Schema) ([]schema.Change, error) {
		// Ent's SQLite adapter ignores descending index annotations.
		if table, ok := desired.Table(entsession.Table); ok {
			for _, index := range table.Indexes {
				for _, part := range index.Parts {
					if part.C != nil && part.C.Name == entsession.FieldUpdatedKey {
						part.Desc = true
					}
				}
			}
		}
		return next.Diff(current, desired)
	})
}
