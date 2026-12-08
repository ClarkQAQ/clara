package agentfs

import (
	"context"
	"errors"
	"io/fs"
	"path"

	"clara/internal/blob"
)

type SkillManifest struct {
	Name     string
	Path     string
	PackName string
	Size     int64
	Shared   bool
}

// DiscoverSkills visits standalone skills, owned pack members, and members of
// accepted shared packs in their workspace namespaces.
func DiscoverSkills(ctx context.Context, store *blob.Store, account string, visit func(SkillManifest) error) error {
	namespace := Namespace{Store: store, Account: account}
	discover := func(root, packName string, shared bool) error {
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
			if err := visit(SkillManifest{Name: path.Base(child.Path), Path: manifest, PackName: packName, Size: info.Size, Shared: shared}); err != nil {
				return err
			}
		}
		return ctx.Err()
	}
	if err := discover(SkillsRoot, "", false); err != nil {
		return err
	}
	packs, err := namespace.List(ctx, SkillPacksRoot)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	for _, pack := range packs {
		if pack.Mode.IsDir() {
			if err := discover(pack.Path, path.Base(pack.Path), false); err != nil {
				return err
			}
		}
	}
	shares, err := store.SharedRoots(ctx, account)
	if err != nil {
		return err
	}
	for _, share := range shares {
		if share.Scope == blob.SkillPacks {
			if err := discover(share.Virtual, share.Name, true); err != nil {
				return err
			}
		}
	}
	return ctx.Err()
}
