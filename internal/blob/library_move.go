package blob

import (
	"context"
	"io/fs"
	"path"
	"slices"

	"clara/internal/db/ent"
	"clara/internal/db/ent/file"
)

// MoveLibraryNodes moves owned files and folders to one destination in a single transaction.
func (s *Store) MoveLibraryNodes(ctx context.Context, actor string, ids []string, parentID string) error {
	if len(ids) == 0 || parentID == "" {
		return fs.ErrInvalid
	}
	if len(ids) > MaxTreeEntries {
		return ErrTreeLimit
	}
	nodeIDs := make([]string, 0, len(ids))
	seen := make(map[string]bool, len(ids))
	for _, id := range ids {
		if !ValidFileID(id) {
			return fs.ErrInvalid
		}
		if !seen[id] {
			seen[id] = true
			nodeIDs = append(nodeIDs, id)
		}
	}
	return s.writeAccount(ctx, actor, false, func(tx *ent.Tx) error {
		parent := "/"
		if parentID != "root" {
			folder, err := s.LibraryEntryTx(ctx, tx, actor, parentID)
			if err != nil {
				return err
			}
			if folder.OwnerID != actor || folder.Scope != Space || folder.Kind != "folder" {
				return fs.ErrPermission
			}
			parent = folder.Path
		}

		client := tx.Client()
		access, err := s.libraryAccess(ctx, client, actor)
		if err != nil {
			return err
		}
		store := s.Scope(Space)
		sources := make([]string, 0, len(nodeIDs))
		folders := make(map[string]bool)
		for batch := range slices.Chunk(nodeIDs, fileBatchSize) {
			rows, err := access.base(client, "", false).Where(file.PublicIDIn(batch...)).
				Select(file.FieldAccountID, file.FieldKind, file.FieldLibraryKind, file.FieldPath).All(ctx)
			if err != nil {
				return err
			}
			if len(rows) != len(batch) {
				return fs.ErrNotExist
			}
			for _, row := range rows {
				if row.AccountID != actor || Scope(row.Kind) != Space {
					return fs.ErrPermission
				}
				from, err := store.mutableTree(string(row.Path))
				if err != nil {
					return err
				}
				sources = append(sources, from)
				if row.LibraryKind == "folder" {
					folders[from] = true
				}
			}
		}

		for _, from := range sources {
			if selectedAncestor(from, folders) {
				continue
			}
			if underPath(parent, from) {
				return fs.ErrInvalid
			}
			to := path.Join(parent, path.Base(from))
			if to == from {
				continue
			}
			if _, err := store.mutableTree(to); err != nil {
				return err
			}
			if err := store.checkMissing(ctx, client, actor, to); err != nil {
				return err
			}
			if err := store.renameTree(ctx, tx, actor, from, to); err != nil {
				return err
			}
		}
		return nil
	})
}
