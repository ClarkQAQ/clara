package blob

import (
	"context"
	"io/fs"
	"path"

	"clara/internal/db/ent"
	"clara/internal/db/ent/file"
)

type DeleteFileTarget struct {
	ID, Path                    string
	Recursive, ConversationFile bool
}

// DeleteFiles moves the selection to the recycle bin in a single transaction.
func (s *Store) DeleteFiles(ctx context.Context, account string, targets []DeleteFileTarget) error {
	if len(targets) == 0 || len(targets) > 10000 {
		return fs.ErrInvalid
	}
	type selection struct {
		entry Entry
		scope *ScopedStore
	}
	return s.writeAccount(ctx, account, false, func(tx *ent.Tx) error {
		client := tx.Client()
		conversation := s.Scope(ConversationFiles)
		selected := make([]selection, 0, len(targets))
		seen := make(map[int64]DeleteFileTarget, len(targets))
		recursiveDirectories := make(map[string]bool)
		for _, target := range targets {
			id, err := storageID(target.ID)
			if err != nil {
				return err
			}
			if previous, duplicate := seen[id]; duplicate {
				if previous != target {
					return fs.ErrInvalid
				}
				continue
			}
			seen[id] = target
			scope := s.ScopedStore
			if target.ConversationFile {
				scope = conversation
			}
			name, err := scope.mutableTree(target.Path)
			if err != nil || name != target.Path {
				return fs.ErrInvalid
			}
			query := scope.nodes(client, account).Where(file.IDEQ(id), filePath(name)).WithBlob()
			if target.ConversationFile {
				if target.Recursive {
					return fs.ErrInvalid
				}
				query.Where(file.OriginConversationIDNEQ(""), visibleConversationFile, temporaryConversationFile)
			}
			row, err := query.Only(ctx)
			if err != nil {
				return fileError(err)
			}
			entry := nodeEntry(row).Entry
			if err := scope.checkRecursiveRemove(ctx, client, account, entry, target.Recursive); err != nil {
				return err
			}
			if scope.kind == Space && entry.Mode.IsDir() && target.Recursive {
				recursiveDirectories[entry.Path] = true
			}
			selected = append(selected, selection{entry: entry, scope: scope})
		}
		for _, item := range selected {
			if item.scope.kind == Space && selectedAncestor(item.entry.Path, recursiveDirectories) {
				continue
			}
			if err := item.scope.removeTree(ctx, tx, account, item.entry); err != nil {
				return err
			}
		}
		return nil
	})
}

func selectedAncestor(name string, directories map[string]bool) bool {
	for ancestor := path.Dir(name); ancestor != "/"; ancestor = path.Dir(ancestor) {
		if directories[ancestor] {
			return true
		}
	}
	return false
}
