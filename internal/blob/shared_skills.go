package blob

import (
	"context"
	"errors"
	"io/fs"
	"path"
	"strconv"
	"time"

	"clara/internal/db/ent"
	"clara/internal/db/ent/file"
	"clara/internal/db/ent/storagegrant"
)

const sharedSkillMount = "/mnt/shared-skills"

func skillVersionPath(id, version string) string {
	return path.Join("/", id, version)
}

func (s *Store) EnableSharedSkill(ctx context.Context, actor, rawID, expected string) error {
	id, err := storageID(rawID)
	if err != nil {
		return err
	}
	owner, err := s.db.File.Query().Where(file.IDEQ(id)).Select(file.FieldAccountID).String(ctx)
	if err != nil {
		return fileError(err)
	}
	return s.writeAccount(ctx, owner, true, func(tx *ent.Tx) error {
		access, err := resolveShare(ctx, tx.Client(), actor, id, false)
		if err != nil {
			return err
		}
		if Scope(access.node.Kind) != Skills {
			return fs.ErrInvalid
		}
		previous := access.grant.SkillVersion
		if expected == previous {
			return nil
		}
		if expected != "" {
			source := s.Scope(Skills)
			root := string(access.node.Path)
			files, err := source.readTreeEntries(ctx, tx.Client(), owner, root, MaxTreeEntries)
			if err != nil {
				return err
			}
			if versionFor(files) != expected {
				return ErrVersionConflict
			}
			if _, err := source.findFile(ctx, tx.Client(), owner, path.Join(root, "SKILL.md")); err != nil {
				return err
			}
			if err := s.pinSkillVersion(ctx, tx, owner, root, skillVersionPath(rawID, expected), source); err != nil {
				return err
			}
		}
		if err := access.grant.Update().SetSkillVersion(expected).Exec(ctx); err != nil {
			return err
		}
		if err := s.releaseSkillVersion(ctx, tx, access.grant, previous); err != nil {
			return err
		}
		return s.recordShareActivity(ctx, tx, access.node.ID, actor)
	})
}

func (s *Store) pinSkillVersion(ctx context.Context, tx *ent.Tx, owner, from, to string, source *ScopedStore) error {
	snapshots := s.Scope(sharedSkillSnapshot)
	if _, err := snapshots.findFile(ctx, tx.Client(), owner, to); err == nil {
		return nil
	} else if !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	entries, err := source.moveEntries(ctx, tx.Client(), owner, from, to)
	if err != nil {
		return err
	}
	var size int64
	for i := range entries {
		size += entries[i].Size
		entries[i].text = ""
	}
	if err := s.checkQuota(ctx, tx.Client(), owner, size, time.Now().UnixMilli()); err != nil {
		return err
	}
	if err := snapshots.makeDirs(ctx, tx, owner, path.Dir(to), 0700); err != nil {
		return err
	}
	return snapshots.createFiles(ctx, tx, owner, entries)
}

func (s *Store) releaseSkillVersion(ctx context.Context, tx *ent.Tx, grant *ent.StorageGrant, version string) error {
	if version == "" {
		return nil
	}
	kept, err := tx.StorageGrant.Query().Where(storagegrant.NodeIDEQ(grant.NodeID), storagegrant.SkillVersionEQ(version)).Exist(ctx)
	if err != nil || kept {
		return err
	}
	store := s.Scope(sharedSkillSnapshot)
	name := skillVersionPath(strconv.FormatInt(grant.NodeID, 10), version)
	entry, err := store.stat(ctx, tx.Client(), grant.OwnerID, name)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	return store.removeTree(ctx, tx, grant.OwnerID, entry)
}

func (s *Store) SharedSkillRoots(ctx context.Context, actor string) ([]SearchRoot, error) {
	return s.sharedRoots(ctx, actor, true)
}

func (s *Store) SharedSkillStat(ctx context.Context, actor, id, name string) (Entry, error) {
	return s.sharedStat(ctx, actor, id, name, true)
}

func (s *Store) SharedSkillList(ctx context.Context, actor, id, name string) ([]Entry, error) {
	return s.sharedList(ctx, actor, id, name, true)
}

func (s *Store) SharedSkillReadVersion(ctx context.Context, actor, id, name string) ([]byte, string, error) {
	return s.sharedReadVersion(ctx, actor, id, name, true)
}

func (s *Store) SharedSkillDownloadMetadata(ctx context.Context, actor, id, name string) (DownloadContent, error) {
	return s.sharedDownloadMetadata(ctx, actor, id, name, true)
}
