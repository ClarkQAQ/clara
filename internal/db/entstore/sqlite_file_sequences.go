package entstore

import (
	"context"

	"ariga.io/atlas/sql/migrate"
	"entgo.io/ent/dialect"
	entsql "entgo.io/ent/dialect/sql"
	"entgo.io/ent/dialect/sql/schema"
)

type sqliteFileSequence struct {
	Name string
	Seq  int64
}

func readSQLiteFileSequences(ctx context.Context, tx dialect.ExecQuerier) ([]sqliteFileSequence, error) {
	var rows entsql.Rows
	if err := tx.Query(ctx, "SELECT EXISTS (SELECT 1 FROM sqlite_schema WHERE name = 'sqlite_sequence')", []any{}, &rows); err != nil {
		return nil, err
	}
	exists, err := entsql.ScanBool(&rows)
	rows.Close()
	if err != nil || !exists {
		return nil, err
	}
	if err := tx.Query(ctx, `SELECT name, seq FROM sqlite_sequence
		WHERE name IN ('files', 'trash_files', 'storage_changes', 'asset_changes')`, []any{}, &rows); err != nil {
		return nil, err
	}
	defer rows.Close()
	var sequences []sqliteFileSequence
	if err := entsql.ScanSlice(&rows, &sequences); err != nil {
		return nil, err
	}
	return sequences, nil
}

// Rebuilding an SQLite table resets its sequence to the highest retained row.
// Preserve deleted IDs referenced by trash entries and retained event cursors.
func preserveSQLiteFileSequences(next schema.Applier) schema.Applier {
	return schema.ApplyFunc(func(ctx context.Context, tx dialect.ExecQuerier, plan *migrate.Plan) error {
		sequences, err := readSQLiteFileSequences(ctx, tx)
		if err != nil {
			return err
		}
		if err := next.Apply(ctx, tx, plan); err != nil {
			return err
		}
		for _, sequence := range sequences {
			var result entsql.Result
			if err := tx.Exec(ctx, "UPDATE sqlite_sequence SET seq = MAX(seq, ?) WHERE name = ?",
				[]any{sequence.Seq, sequence.Name}, &result); err != nil {
				return err
			}
			affected, err := result.RowsAffected()
			if err != nil {
				return err
			}
			if affected == 0 {
				if err := tx.Exec(ctx, "INSERT INTO sqlite_sequence (name, seq) VALUES (?, ?)",
					[]any{sequence.Name, sequence.Seq}, nil); err != nil {
					return err
				}
			}
		}
		return nil
	})
}
