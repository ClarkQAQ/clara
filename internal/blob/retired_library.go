package blob

import (
	"context"
	"time"

	"clara/internal/db/ent"
	"clara/internal/db/ent/assetchange"
	storedblob "clara/internal/db/ent/blob"
	"clara/internal/db/ent/file"
	"clara/internal/db/ent/specialfile"
	"clara/internal/db/ent/storagechange"
	"clara/internal/db/ent/storagegrant"
	"clara/internal/db/ent/trashfile"
	"clara/internal/db/ent/trashitem"
	"entgo.io/ent/dialect/sql"
)

// PurgeRetiredStandaloneAssets removes the old personal libraries before the
// server starts accepting requests. Blob collection follows the normal grace period.
func (s *Store) PurgeRetiredStandaloneAssets(ctx context.Context) error {
	kinds := []string{"skills", "stickers", "shared_skill_snapshot"}
	files := file.KindIn(kinds...)
	specialFiles := specialfile.KindIn(kinds...)
	trash := trashitem.KindIn(kinds...)
	retiredFileNode := func(sel *sql.Selector, column string) *sql.Predicate {
		builder := sql.Dialect(sel.Dialect())
		table := builder.Table(file.Table)
		ids := builder.Select(table.C(file.FieldID)).From(table)
		files(ids)
		return sql.In(sel.C(column), ids)
	}
	return s.db.Write(ctx, func(tx *ent.Tx) error {
		if err := s.db.LockInstallation(ctx, tx); err != nil {
			return err
		}
		now := time.Now()
		if _, err := tx.Blob.Update().Where(storedblob.Or(storedblob.HasFilesWith(files), storedblob.HasSpecialFilesWith(specialFiles))).
			SetTouchedAt(now.UnixMilli()).Save(ctx); err != nil {
			return err
		}
		if _, err := tx.StorageChange.Delete().Where(storagechange.Or(storagechange.ScopeIn(kinds...), storagechange.And(
			storagechange.ScopeEQ(shareActivity), func(sel *sql.Selector) {
				builder := sql.Dialect(sel.Dialect())
				table := builder.Table(trashfile.Table)
				trashNodes := builder.Select(table.C(trashfile.FieldNodeID)).From(table)
				trashfile.HasItemWith(trash)(trashNodes)
				sel.Where(sql.Or(retiredFileNode(sel, storagechange.FieldNodeID), sql.In(sel.C(storagechange.FieldNodeID), trashNodes)))
			}))).Exec(ctx); err != nil {
			return err
		}
		if _, err := tx.StorageGrant.Delete().Where(storagegrant.Or(storagegrant.SkillVersionNEQ(""), func(sel *sql.Selector) {
			sel.Where(retiredFileNode(sel, storagegrant.FieldNodeID))
		})).Exec(ctx); err != nil {
			return err
		}
		if err := s.purgeTrash(ctx, tx, now, false, trash); err != nil {
			return err
		}
		if _, err := tx.AssetChange.Delete().Where(assetchange.KindIn(kinds...)).Exec(ctx); err != nil {
			return err
		}
		if _, err := tx.File.Delete().Where(files).Exec(ctx); err != nil {
			return err
		}
		_, err := tx.SpecialFile.Delete().Where(specialFiles).Exec(ctx)
		return err
	})
}
