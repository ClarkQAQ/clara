package testutil

import (
	"context"
	"database/sql"

	"clara-cloud/internal/db"
)

func Account(ctx context.Context, store *db.Store, id, email string) error {
	return store.Atomic(ctx, db.OwnerModules(), func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, "INSERT INTO accounts(id,email,password_hash,created_at) VALUES(?,?,'',0)", id, email); err != nil {
			return err
		}
		return db.AddOwners(ctx, tx, id)
	})
}
