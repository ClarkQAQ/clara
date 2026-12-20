package blob

import (
	"context"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"io/fs"
	"slices"

	"clara/internal/db/ent"
	"clara/internal/db/ent/file"

	_ "golang.org/x/image/webp"
)

func (s *Store) SharedFileOwners(ctx context.Context, tx *ent.Tx, ids []string) ([]string, error) {
	var owners []string
	for _, rawID := range ids {
		if !ValidFileID(rawID) {
			return nil, fs.ErrInvalid
		}
		node, err := tx.File.Query().Where(file.PublicIDEQ(rawID)).Only(ctx)
		if ent.IsNotFound(err) {
			continue
		}
		if err != nil {
			return nil, err
		}
		if Scope(node.Namespace) == Space {
			owners = append(owners, node.AccountID)
		}
	}
	slices.Sort(owners)
	return slices.Compact(owners), nil
}
