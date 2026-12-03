package entstore

import (
	"context"
	"slices"

	"clara/internal/db/ent"
	"clara/internal/db/ent/specialfile"
)

func (s *Store) migrateStorageNodes(ctx context.Context) error {
	for {
		first, err := s.SpecialFile.Query().Order(ent.Asc(specialfile.FieldAccountID), ent.Asc(specialfile.FieldID)).First(ctx)
		if ent.IsNotFound(err) {
			return nil
		}
		if err != nil {
			return err
		}
		if err := s.migrateAccountNodes(ctx, first.AccountID); err != nil {
			return err
		}
	}
}

func (s *Store) migrateAccountNodes(ctx context.Context, accountID string) error {
	return s.Write(ctx, func(tx *ent.Tx) error {
		if err := s.LockInstallation(ctx, tx); err != nil {
			return err
		}
		if _, err := s.LockAccount(ctx, tx, accountID); err != nil {
			if ent.IsNotFound(err) {
				return nil
			}
			return err
		}
		for {
			rows, err := tx.SpecialFile.Query().Where(specialfile.AccountIDEQ(accountID)).Order(ent.Asc(specialfile.FieldID)).Limit(200).All(ctx)
			if err != nil || len(rows) == 0 {
				return err
			}
			for batch := range slices.Chunk(rows, 50) {
				inserts := make([]*ent.FileCreate, 0, len(batch))
				ids := make([]int64, 0, len(batch))
				for _, row := range batch {
					inserts = append(inserts, tx.File.Create().SetAccountID(row.AccountID).SetKind(row.Kind).SetPath(row.Path).
						SetNillableDigest(row.Digest).SetMode(row.Mode).SetModifiedAt(row.ModifiedAt))
					ids = append(ids, row.ID)
				}
				if err := tx.File.CreateBulk(inserts...).Exec(ctx); err != nil {
					return err
				}
				if _, err := tx.SpecialFile.Delete().Where(specialfile.IDIn(ids...)).Exec(ctx); err != nil {
					return err
				}
			}
		}
	})
}
