package blob

import (
	"context"
	"errors"
	"io/fs"
	"path"

	"clara/internal/db/ent"
	"clara/internal/db/ent/storagegrant"
)

// releaseSkillVersion cleans up a snapshot from a legacy single-skill share.
func (s *Store) releaseSkillVersion(ctx context.Context, tx *ent.Tx, grant *ent.StorageGrant, version string) error {
	if version == "" {
		return nil
	}
	kept, err := tx.StorageGrant.Query().Where(storagegrant.NodeIDEQ(grant.NodeID), storagegrant.SkillVersionEQ(version)).Exist(ctx)
	if err != nil || kept {
		return err
	}
	store := s.Scope(sharedSkillSnapshot)
	name := path.Join("/", nodeIDString(grant.NodeID), version)
	entry, err := store.stat(ctx, tx.Client(), grant.OwnerID, name)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	return store.removeTree(ctx, tx, grant.OwnerID, entry)
}
