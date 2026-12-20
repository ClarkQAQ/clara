package blob

import (
	"bytes"
	"context"
	"encoding/json"
	"io/fs"
	"maps"
	"strings"
	"time"
	"unicode/utf8"

	ent "clara/ent/cloud"
	store "clara/internal/store/cloud"
)

func encodeMeta(meta map[string]any) (json.RawMessage, error) {
	if meta == nil {
		return json.RawMessage(`{}`), nil
	}
	encoded, err := json.Marshal(meta)
	if err != nil || len(encoded) > 32<<10 || strings.Contains(string(encoded), `\u0000`) {
		return nil, fs.ErrInvalid
	}
	return encoded, nil
}

func (s *ScopedStore) PatchMeta(ctx context.Context, account, name string, patch map[string]any, expected int64) (Entry, error) {
	name, err := s.clean(name)
	if err != nil {
		return Entry{}, err
	}
	var entry Entry
	err = s.writeAccount(ctx, account, false, func(tx *ent.Tx) error {
		entry, err = s.patchMeta(ctx, tx, account, name, patch, expected)
		return err
	})
	return entry, err
}

func (s *ScopedStore) patchMeta(ctx context.Context, tx *ent.Tx, account, name string, patch map[string]any, expected int64) (Entry, error) {
	current, err := s.findFile(ctx, tx.Client(), account, name)
	if err != nil {
		return Entry{}, err
	}
	if current.MetaRevision != expected {
		return current.Entry, ErrVersionConflict
	}
	meta := mergeMeta(current.Meta, patch)
	encoded, err := encodeMeta(meta)
	if err != nil {
		return Entry{}, err
	}
	item, err := tx.File.UpdateOneID(current.id).SetMeta(encoded).AddMetaRevision(1).Save(ctx)
	if err != nil {
		return Entry{}, err
	}
	if err := s.updateNodeIndex(ctx, tx, item, true); err != nil {
		return Entry{}, err
	}
	previous, _ := encodeMeta(current.Meta)
	current.Meta, current.MetaRevision = meta, item.MetaRevision
	return current.Entry, s.recordChange(ctx, tx, account, "meta", item, "", !bytes.Equal(previous, encoded))
}

func mergeMeta(current, patch map[string]any) map[string]any {
	updated := make(map[string]any, len(current)+len(patch))
	maps.Copy(updated, current)
	for key, value := range patch {
		switch value := value.(type) {
		case nil:
			delete(updated, key)
		case map[string]any:
			previous, _ := updated[key].(map[string]any)
			updated[key] = mergeMeta(previous, value)
		default:
			updated[key] = value
		}
	}
	return updated
}

func (s *ScopedStore) recordChange(ctx context.Context, tx *ent.Tx, account, operation string, entry *ent.File, oldPath string, changed bool) error {
	if entry.LibraryHidden {
		return nil
	}
	insert := tx.StorageChange.Create().SetAccountID(account).SetScope(string(s.kind)).
		SetOperation(operation).SetNodeID(entry.ID).SetPublicID(entry.PublicID).SetPath(entry.Path).SetMetaRevision(entry.MetaRevision).
		SetCreatedAt(time.Now().UnixMilli())
	if entry.Digest != nil {
		insert.SetRevision(*entry.Digest)
	}
	if oldPath != "" && utf8.ValidString(oldPath) {
		insert.SetPreviousPath([]byte(oldPath))
	}
	if err := insert.Exec(ctx); err != nil {
		return err
	}
	if s.batchChanges {
		s.changed = true
	} else {
		s.notifyChanges(ctx, tx, account, changed)
	}
	return nil
}

func (s *ScopedStore) notifyChanges(ctx context.Context, tx *ent.Tx, account string, changed bool) {
	if changed {
		store.MarkChangeAfterCommit(ctx, tx)
	}
	s.db.NotifyStorageAfterCommit(tx, account)
}
