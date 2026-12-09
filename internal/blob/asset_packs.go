package blob

import (
	"context"
	"io/fs"
	"path"
	"strings"
	"unicode"
	"unicode/utf8"

	"clara/internal/db/ent"
	"clara/internal/db/ent/file"
)

type Pack struct {
	ID, Name, Owner, Role string
	Kind                  Scope
}

func (s Scope) isPack() bool { return s == SkillPacks || s == StickerPacks }

func packRoot(name string) string {
	part, _, _ := strings.Cut(strings.TrimPrefix(name, "/"), "/")
	return "/" + part
}

func packName(name string) (string, error) {
	name = strings.TrimSpace(name)
	if name == "" || name == "." || name == ".." || len(name) > 255 || !utf8.ValidString(name) ||
		strings.ContainsAny(name, `/\:`) || strings.ContainsFunc(name, unicode.IsControl) {
		return "", fs.ErrInvalid
	}
	return "/" + name, nil
}

func isPackNode(node *ent.File) bool {
	return Scope(node.Kind).isPack() && fs.FileMode(node.Mode).IsDir() && path.Dir(string(node.Path)) == "/"
}

func (s *ScopedStore) requirePackRoot(ctx context.Context, client *ent.Client, owner, name string) error {
	if !s.kind.isPack() {
		return nil
	}
	return s.isDirectory(ctx, client, owner, packRoot(name))
}

func resolvePack(ctx context.Context, client *ent.Client, actor string, id int64, edit bool) (shareAccess, error) {
	node, err := client.File.Get(ctx, id)
	if err != nil {
		return shareAccess{}, fileError(err)
	}
	if !isPackNode(node) {
		return shareAccess{}, fs.ErrNotExist
	}
	if node.AccountID != actor {
		return resolveShare(ctx, client, actor, id, edit)
	}
	return shareAccess{node: node}, activeStorageAccount(ctx, client, actor)
}

func packView(ctx context.Context, client *ent.Client, access shareAccess) (Pack, error) {
	node := access.node
	owner, err := client.Account.Get(ctx, node.AccountID)
	if err != nil {
		return Pack{}, fileError(err)
	}
	role := "owner"
	ownerName := owner.DisplayName
	if access.grant != nil {
		role = access.grant.Role
		ownerName = packOwnerName(owner)
	}
	return Pack{ID: nodeIDString(node.ID), Name: path.Base(string(node.Path)), Owner: ownerName, Role: role, Kind: Scope(node.Kind)}, nil
}

func packOwnerName(owner *ent.Account) string {
	if name := strings.TrimSpace(owner.DisplayName); name != "" {
		return name
	}
	return owner.ID
}

func (s *Store) ListPacks(ctx context.Context, actor string, kind Scope) ([]Pack, error) {
	if !kind.isPack() {
		return nil, fs.ErrInvalid
	}
	result := []Pack{}
	err := s.db.Read(ctx, func(tx *ent.Tx) error {
		if err := activeStorageAccount(ctx, tx.Client(), actor); err != nil {
			return err
		}
		owner, err := tx.Account.Get(ctx, actor)
		if err != nil {
			return fileError(err)
		}
		store := s.Scope(kind)
		entries, err := store.listFiles(ctx, tx.Client(), actor, store.children("/"), MaxTreeEntries+1, ent.Asc(file.FieldPath))
		if err != nil {
			return err
		}
		if len(entries) > MaxTreeEntries {
			return ErrTreeLimit
		}
		for _, entry := range entries {
			if entry.Mode.IsDir() {
				result = append(result, Pack{ID: entry.ID, Name: path.Base(entry.Path), Owner: owner.DisplayName, Role: "owner", Kind: kind})
			}
		}
		return nil
	})
	return result, err
}

func (s *Store) CreatePack(ctx context.Context, actor string, kind Scope, name string) (Pack, error) {
	if !kind.isPack() {
		return Pack{}, fs.ErrInvalid
	}
	root, err := packName(name)
	if err != nil {
		return Pack{}, err
	}
	store := s.Scope(kind)
	ctx = capturePackHistory(ctx, kind, "create")
	var result Pack
	err = s.writeAccount(ctx, actor, false, func(tx *ent.Tx) error {
		if err := activeStorageAccount(ctx, tx.Client(), actor); err != nil {
			return err
		}
		if err := store.createDirectory(ctx, tx, actor, root, 0755); err != nil {
			return err
		}
		node, err := store.nodes(tx.Client(), actor).Where(filePath(root)).Only(ctx)
		if err != nil {
			return fileError(err)
		}
		result, err = packView(ctx, tx.Client(), shareAccess{node: node})
		return err
	})
	return result, err
}

func (s *Store) GetPack(ctx context.Context, actor, rawID string) (Pack, error) {
	id, err := storageID(rawID)
	if err != nil {
		return Pack{}, err
	}
	var result Pack
	err = s.db.Read(ctx, func(tx *ent.Tx) error {
		access, err := resolvePack(ctx, tx.Client(), actor, id, false)
		if err != nil {
			return err
		}
		result, err = packView(ctx, tx.Client(), access)
		return err
	})
	return result, err
}

func (s *Store) RenamePack(ctx context.Context, actor, rawID, name string) error {
	to, err := packName(name)
	if err != nil {
		return err
	}
	return s.withPackWrite(ctx, actor, rawID, "/", true, func(ctx context.Context, store *ScopedStore, owner, from string) error {
		return store.Rename(ctx, owner, from, to)
	})
}

func (s *Store) DeletePack(ctx context.Context, actor, rawID string) error {
	return s.withPackWrite(ctx, actor, rawID, "/", true, func(ctx context.Context, store *ScopedStore, owner, physical string) error {
		return store.Remove(ctx, owner, physical, true)
	})
}

func (s *Store) withPackRead(ctx context.Context, actor, rawID, name string, run func(*ent.Client, *ScopedStore, string, string, string) error) error {
	id, err := storageID(rawID)
	if err != nil {
		return err
	}
	return s.db.Read(ctx, func(tx *ent.Tx) error {
		access, err := resolvePack(ctx, tx.Client(), actor, id, false)
		if err != nil {
			return err
		}
		physical, err := sharePath(access, name)
		if err != nil {
			return err
		}
		store := s.Scope(Scope(access.node.Kind))
		if _, err := store.clean(physical); err != nil {
			return err
		}
		return run(tx.Client(), store, access.node.AccountID, physical, string(access.node.Path))
	})
}

func (s *Store) withPackWrite(ctx context.Context, actor, rawID, name string, rootAccess bool, run func(context.Context, *ScopedStore, string, string) error) error {
	return s.withPackEditor(ctx, actor, rawID, func(ctx context.Context, store *ScopedStore, access shareAccess) error {
		physical, err := sharePath(access, name)
		if err != nil {
			return err
		}
		root := string(access.node.Path)
		if rootAccess && access.node.AccountID != actor || !rootAccess && physical == root {
			return fs.ErrPermission
		}
		return run(ctx, store, access.node.AccountID, physical)
	})
}

func (s *Store) withPackWriteRoot(ctx context.Context, actor, rawID string, run func(context.Context, *ScopedStore, string, string) error) error {
	return s.withPackEditor(ctx, actor, rawID, func(ctx context.Context, store *ScopedStore, access shareAccess) error {
		return run(ctx, store, access.node.AccountID, string(access.node.Path))
	})
}

func (s *Store) withPackEditor(ctx context.Context, actor, rawID string, run func(context.Context, *ScopedStore, shareAccess) error) error {
	id, err := storageID(rawID)
	if err != nil {
		return err
	}
	var access shareAccess
	err = s.db.Read(ctx, func(tx *ent.Tx) error {
		access, err = resolvePack(ctx, tx.Client(), actor, id, true)
		return err
	})
	if err != nil {
		return err
	}
	root := string(access.node.Path)
	ctx = context.WithValue(ctx, shareWriteKey{}, shareWriteCheck{actor: actor, root: root, id: id, pack: true})
	return run(ctx, s.Scope(Scope(access.node.Kind)), access)
}

func (s *Store) PackList(ctx context.Context, actor, id, name string) ([]Entry, error) {
	return s.listSharedEntries(ctx, name, func(name string, run sharedReader) error {
		return s.withPackRead(ctx, actor, id, name, run)
	})
}

func (s *Store) PackStat(ctx context.Context, actor, id, name string) (Entry, error) {
	return s.statSharedEntry(ctx, name, func(name string, run sharedReader) error {
		return s.withPackRead(ctx, actor, id, name, run)
	})
}

func (s *Store) PackReadVersion(ctx context.Context, actor, id, name string) ([]byte, string, error) {
	return s.readSharedEntry(ctx, name, func(name string, run sharedReader) error {
		return s.withPackRead(ctx, actor, id, name, run)
	})
}

func (s *Store) PackDownloadMetadata(ctx context.Context, actor, id, name string) (DownloadContent, error) {
	return downloadSharedEntry(ctx, name, func(name string, run sharedReader) error {
		return s.withPackRead(ctx, actor, id, name, run)
	})
}

func (s *Store) PackWriteStaged(ctx context.Context, actor, id, name string, source *StagedContent, overwrite bool, revision string) (string, error) {
	var result string
	err := s.withPackWrite(ctx, actor, id, name, false, func(ctx context.Context, store *ScopedStore, owner, physical string) error {
		var err error
		result, err = store.WriteStaged(ctx, owner, physical, source, 0600, false, overwrite, revision)
		return err
	})
	return result, err
}

func (s *Store) PackRename(ctx context.Context, actor, id, from, to string, overwrite bool) error {
	return s.withPackWrite(ctx, actor, id, from, false, func(ctx context.Context, store *ScopedStore, owner, source string) error {
		clean, err := Clean(to)
		if err != nil {
			return err
		}
		if clean == "/" {
			return fs.ErrPermission
		}
		destination := path.Join(packRoot(source), clean)
		if overwrite {
			return store.RenameReplacing(ctx, owner, source, destination)
		}
		return store.Rename(ctx, owner, source, destination)
	})
}

func (s *Store) PackRemove(ctx context.Context, actor, id, name string, recursive bool) error {
	return s.withPackWrite(ctx, actor, id, name, false, func(ctx context.Context, store *ScopedStore, owner, physical string) error {
		return store.Remove(ctx, owner, physical, recursive)
	})
}

func (s *Store) PackMkdir(ctx context.Context, actor, id, name string) error {
	return s.withPackWrite(ctx, actor, id, name, false, func(ctx context.Context, store *ScopedStore, owner, physical string) error {
		return store.Mkdir(ctx, owner, physical, 0755, false)
	})
}
