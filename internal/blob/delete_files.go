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
	if len(targets) == 0 {
		return fs.ErrInvalid
	}
	return s.writeAccount(ctx, account, false, func(tx *ent.Tx) error {
		client := tx.Client()
		selected := make([]Entry, 0, len(targets))
		seen := make(map[string]DeleteFileTarget, len(targets))
		recursiveDirectories := make(map[string]bool)
		for _, target := range targets {
			if !ValidFileID(target.ID) {
				return fs.ErrInvalid
			}
			if previous, duplicate := seen[target.ID]; duplicate {
				if previous != target {
					return fs.ErrInvalid
				}
				continue
			}
			seen[target.ID] = target
			query := s.nodes(client, account).Where(file.PublicIDEQ(target.ID)).WithBlob()
			if target.ConversationFile {
				if target.Recursive || ChatFileID(target.Path) != target.ID {
					return fs.ErrInvalid
				}
				query.Where(file.OriginConversationIDNEQ(""))
			} else if target.Path != "" {
				query.Where(filePath(target.Path))
			}
			row, err := query.Only(ctx)
			if err != nil {
				return fileError(err)
			}
			entry := nodeEntry(row).Entry
			if name, err := s.mutableTree(entry.Path); err != nil || name != entry.Path {
				return fs.ErrInvalid
			}
			if err := s.checkRecursiveRemove(ctx, client, account, entry, target.Recursive); err != nil {
				return err
			}
			if entry.Mode.IsDir() && target.Recursive {
				recursiveDirectories[entry.Path] = true
			}
			selected = append(selected, entry)
		}
		for _, item := range selected {
			if selectedAncestor(item.Path, recursiveDirectories) {
				continue
			}
			if err := s.removeTree(ctx, tx, account, item); err != nil {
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
