package agentfs

import (
	"context"
	"errors"
	"io/fs"
	"path"

	"clara/internal/blob"
)

type SkillManifest struct {
	EntryID  string
	Name     string
	Path     string
	PackName string
	Size     int64
	Shared   bool
}

// DiscoverSkills visits skills in owned and accepted shared packs.
func DiscoverSkills(ctx context.Context, store *blob.Store, account string, visit func(SkillManifest) error) error {
	if err := DiscoverOwnedSkills(ctx, store, account, visit); err != nil {
		return err
	}
	return DiscoverSharedSkills(ctx, store, account, visit)
}

func discoverSkillPack(ctx context.Context, namespace Namespace, root, packName string, shared bool, visit func(SkillManifest) error) error {
	children, err := namespace.List(ctx, root)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	for _, child := range children {
		if err := ctx.Err(); err != nil {
			return err
		}
		if !child.Mode.IsDir() {
			continue
		}
		manifest := path.Join(child.Path, "SKILL.md")
		info, err := namespace.Stat(ctx, manifest)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return err
		}
		if !info.Mode.IsRegular() {
			continue
		}
		if err := visit(SkillManifest{EntryID: child.ID, Name: path.Base(child.Path), Path: manifest, PackName: packName, Size: info.Size, Shared: shared}); err != nil {
			return err
		}
	}
	return ctx.Err()
}

func DiscoverOwnedSkills(ctx context.Context, store *blob.Store, account string, visit func(SkillManifest) error) error {
	namespace := Namespace{Store: store, Account: account}
	packs, err := namespace.List(ctx, SkillPacksRoot)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	for _, pack := range packs {
		if pack.Mode.IsDir() {
			if err := discoverSkillPack(ctx, namespace, pack.Path, path.Base(pack.Path), false, visit); err != nil {
				return err
			}
		}
	}
	return ctx.Err()
}

func DiscoverSharedSkills(ctx context.Context, store *blob.Store, account string, visit func(SkillManifest) error) error {
	namespace := Namespace{Store: store, Account: account}
	shares, err := store.SharedRoots(ctx, account)
	if err != nil {
		return err
	}
	for _, share := range shares {
		if share.Scope == blob.SkillPacks {
			if err := discoverSkillPack(ctx, namespace, share.Virtual, share.Name, true, visit); err != nil {
				return err
			}
		}
	}
	return ctx.Err()
}
