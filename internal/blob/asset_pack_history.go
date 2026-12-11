package blob

import (
	"context"
	"errors"
	"io/fs"
	"maps"
	"path"
	"slices"
	"time"

	"clara/internal/db/ent"
	"clara/internal/db/ent/assetchange"
	"clara/internal/db/ent/file"
	"clara/internal/db/ent/storagegrant"
)

type PackChange struct {
	ID, CreatedAt        int64
	Actor, ActorID       string
	Operation            string
	Paths, PreviousPaths []string
}

type packHistoryKey struct{}

type packHistory struct {
	operation string
	roots     map[string]*ent.File
	changes   map[int64]*packDelta
}

type packDelta struct {
	kind            Scope
	publicID        string
	paths, previous map[string]struct{}
}

func newPackHistory(operation string) *packHistory {
	return &packHistory{operation: operation, roots: make(map[string]*ent.File), changes: make(map[int64]*packDelta)}
}

func capturePackHistory(ctx context.Context, scope Scope, operation string) context.Context {
	if !scope.isPack() {
		return ctx
	}
	if _, exists := ctx.Value(packHistoryKey{}).(*packHistory); exists {
		return ctx
	}
	return context.WithValue(ctx, packHistoryKey{}, newPackHistory(operation))
}

func (h *packHistory) add(root *ent.File, kind Scope, name, old string) {
	item := h.changes[root.ID]
	if item == nil {
		item = &packDelta{kind: kind, publicID: root.PublicID, paths: make(map[string]struct{}), previous: make(map[string]struct{})}
		h.changes[root.ID] = item
	}
	if name != "" {
		item.paths[name] = struct{}{}
	}
	if old != "" {
		item.previous[old] = struct{}{}
	}
}

func (h *packHistory) rootNode(ctx context.Context, tx *ent.Tx, store *ScopedStore, owner, root string) (*ent.File, error) {
	if node := h.roots[root]; node != nil {
		return node, nil
	}
	node, err := store.nodes(tx.Client(), owner).Where(filePath(root)).Select(file.FieldID, file.FieldPublicID).Only(ctx)
	if err != nil {
		return nil, fileError(err)
	}
	h.roots[root] = node
	return node, nil
}

func (s *ScopedStore) recordPackChange(ctx context.Context, tx *ent.Tx, owner, operation string, item *ent.File, old string) error {
	if !s.kind.isPack() {
		return nil
	}
	history, captured := ctx.Value(packHistoryKey{}).(*packHistory)
	if !captured {
		history = newPackHistory(operation)
	}
	name := string(item.Path)
	root := packRoot(name)
	if name == root {
		history.roots[root] = item
		if old != "" {
			history.roots[old] = item
			if err := s.recordPackRenameActivity(ctx, tx, owner, item); err != nil {
				return err
			}
		}
		history.add(item, s.kind, name, old)
	} else {
		node, err := history.rootNode(ctx, tx, s, owner, root)
		if err != nil {
			return err
		}
		var previous string
		if old != "" {
			previousRoot := packRoot(old)
			previous = viewPath("/", previousRoot, old)
			if previousRoot != root {
				previousNode, err := history.rootNode(ctx, tx, s, owner, previousRoot)
				if err != nil {
					return err
				}
				if previousNode.ID != node.ID {
					history.add(previousNode, s.kind, "", previous)
					previous = ""
				}
			}
		}
		relative := viewPath("/", root, name)
		if history.operation == "import" && s.kind == SkillPacks {
			relative = packRoot(relative)
		}
		history.add(node, s.kind, relative, previous)
	}
	if captured {
		return nil
	}
	return history.save(ctx, tx, owner)
}

func (s *ScopedStore) recordPackRenameActivity(ctx context.Context, tx *ent.Tx, owner string, node *ent.File) error {
	recipients, err := tx.StorageGrant.Query().Where(storagegrant.NodeIDEQ(node.ID), storagegrant.OwnerIDEQ(owner)).
		Select(storagegrant.FieldAccountID).Strings(ctx)
	if err != nil {
		return err
	}
	store := &Store{ScopedStore: s}
	for _, recipient := range recipients {
		if err := store.recordShareActivity(ctx, tx, node.ID, node.PublicID, recipient); err != nil {
			return err
		}
	}
	return nil
}

func (h *packHistory) save(ctx context.Context, tx *ent.Tx, owner string) error {
	if len(h.changes) == 0 {
		return nil
	}
	actor := owner
	if check, ok := ctx.Value(shareWriteKey{}).(shareWriteCheck); ok {
		actor = check.actor
	}
	person, err := tx.Account.Get(ctx, actor)
	if err != nil {
		return fileError(err)
	}
	name := person.DisplayName
	if name == "" {
		name = actor
	}
	now := time.Now().UnixMilli()
	for _, id := range slices.Sorted(maps.Keys(h.changes)) {
		change := h.changes[id]
		paths := append([]string{}, slices.Sorted(maps.Keys(change.paths))...)
		previous := append([]string{}, slices.Sorted(maps.Keys(change.previous))...)
		if err := tx.AssetChange.Create().SetOwnerID(owner).SetResourceID(id).SetPublicID(change.publicID).SetKind(string(change.kind)).
			SetActorID(actor).SetActorName(name).SetOperation(h.operation).SetCreatedAt(now).
			SetPaths(paths).SetPreviousPaths(previous).Exec(ctx); err != nil {
			return err
		}
	}
	return nil
}

func (s *Store) PackHistory(ctx context.Context, actor, rawID string, before int64, limit int) ([]PackChange, error) {
	if !ValidFileID(rawID) || before < 0 || limit < 1 || limit > 100 {
		return nil, fs.ErrInvalid
	}
	result := []PackChange{}
	err := s.db.Read(ctx, func(tx *ent.Tx) error {
		query := tx.AssetChange.Query().Where(assetchange.PublicIDEQ(rawID), assetchange.KindIn(string(SkillPacks), string(StickerPacks)))
		if _, err := resolvePack(ctx, tx.Client(), actor, rawID, false); err != nil {
			if !errors.Is(err, fs.ErrNotExist) {
				return err
			}
			if err := activeStorageAccount(ctx, tx.Client(), actor); err != nil {
				return err
			}
			query.Where(assetchange.OwnerIDEQ(actor))
			exists, err := query.Clone().Exist(ctx)
			if err != nil {
				return err
			}
			if !exists {
				return fs.ErrNotExist
			}
		}
		if before > 0 {
			query.Where(assetchange.IDLT(before))
		}
		rows, err := query.Order(ent.Desc(assetchange.FieldID)).Limit(limit).All(ctx)
		if err != nil {
			return err
		}
		for _, row := range rows {
			result = append(result, PackChange{ID: row.ID, CreatedAt: row.CreatedAt, ActorID: row.ActorID, Actor: row.ActorName,
				Operation: row.Operation, Paths: row.Paths, PreviousPaths: row.PreviousPaths})
		}
		return nil
	})
	return result, err
}

func capturePackLifecycle(ctx context.Context, scope Scope, name, operation string) context.Context {
	if path.Dir(name) == "/" && operation == "remove" {
		operation = "delete"
	}
	return capturePackHistory(ctx, scope, operation)
}
