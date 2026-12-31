package code

import (
	"context"
	"database/sql"
	"fmt"

	"ariga.io/atlas/sql/schema"
	ent "clara/ent/code"
	entmigrate "clara/ent/code/migrate"
	entsession "clara/ent/code/session"
	entturn "clara/ent/code/turn"
	"clara/internal/store/schemaext"
	entsql "entgo.io/ent/dialect/sql"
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
	if err := entmigrate.Create(ctx, client.Schema, tables, entschema.WithDiffHook(sessionIndexOrder, schemaext.PreserveDetached)); err != nil {
		return err
	}
	// Keep data upgrades independent of Goose, Ent and SQLite user_version.
	if _, err := db.ExecContext(ctx, "CREATE TABLE IF NOT EXISTS code_data_migrations (version INTEGER PRIMARY KEY)"); err != nil {
		return err
	}
	var version int
	if err := db.QueryRowContext(ctx, "SELECT COALESCE(MAX(version), 0) FROM code_data_migrations").Scan(&version); err != nil {
		return err
	}
	if version < archiveVersion {
		return migrateTranscripts(ctx, client)
	}
	return nil
}

const (
	archiveVersion = 1
	// Commit every 100 turns so an interrupted upgrade can resume in small batches.
	archiveBatchSize = 100
)

func pendingTranscripts(tx *ent.Tx) *ent.TurnQuery {
	return tx.Turn.Query().Where(entturn.TranscriptNotNil(), func(s *entsql.Selector) {
		s.Where(entsql.ExprP("NOT EXISTS (SELECT 1 FROM transcript_messages m WHERE m.turn_id = turns.id)"))
	})
}

func migrateTranscripts(ctx context.Context, client *ent.Client) error {
	// Existing messages are the restart checkpoint. Shared turns are imported once.
	var after string
	for {
		var ids []string
		err := transact(ctx, client, func(tx *ent.Tx) error {
			q := pendingTranscripts(tx)
			if after != "" {
				q.Where(entturn.IDGT(after))
			}
			// Close the ID cursor before loading each transcript on the same connection.
			var err error
			ids, err = q.Order(entturn.ByID()).Limit(archiveBatchSize).IDs(ctx)
			if err != nil {
				return err
			}
			for _, id := range ids {
				if err := importTranscript(ctx, tx, id); err != nil {
					return fmt.Errorf("archive turn %s: %w", id, err)
				}
			}
			if len(ids) == archiveBatchSize {
				return nil
			}
			missing, err := pendingTranscripts(tx).Exist(ctx)
			if err != nil {
				return err
			}
			if missing {
				return fmt.Errorf("incomplete transcript migration")
			}
			_, err = tx.ExecContext(ctx, "INSERT INTO code_data_migrations (version) VALUES (?)", archiveVersion)
			return err
		})
		if err != nil || len(ids) < archiveBatchSize {
			return err
		}
		after = ids[len(ids)-1]
	}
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
