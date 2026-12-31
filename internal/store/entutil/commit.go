package entutil

import (
	"context"

	ent "clara/ent/cloud"
)

func AffectedRows(value ent.Value) bool {
	count, bulk := value.(int)
	return !bulk || count > 0
}

func AfterCommit(mutation interface{ Tx() (*ent.Tx, error) }, invalidate func()) {
	tx, err := mutation.Tx()
	if err != nil {
		invalidate()
		return
	}
	tx.OnCommit(func(next ent.Committer) ent.Committer {
		return ent.CommitFunc(func(ctx context.Context, tx *ent.Tx) error {
			if err := next.Commit(ctx, tx); err != nil {
				return err
			}
			invalidate()
			return nil
		})
	})
}
