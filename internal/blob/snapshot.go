package blob

import (
	"context"
	"io/fs"
	"path"
	"time"

	"clara/internal/db/ent"
)

// SnapshotSpecial adds an ordinary file reference to a special file's content
// within the caller's transaction.
func (s *Store) SnapshotSpecial(ctx context.Context, tx *ent.Tx, account string, kind Scope, from, to string) error {
	if kind == Space {
		return fs.ErrInvalid
	}
	scope := s.Scope(kind)
	source, err := scope.clean(from)
	if err != nil {
		return err
	}
	destination, err := Clean(to)
	if err != nil {
		return err
	}
	if source == "/" || source != from || destination == "/" || destination != to {
		return fs.ErrInvalid
	}
	if _, err := s.db.LockAccount(ctx, tx, account); err != nil {
		return fileError(err)
	}
	client := tx.Client()
	entry, err := scope.findFile(ctx, client, account, source)
	if err != nil {
		return err
	}
	if entry.digest == nil {
		return fs.ErrNotExist
	}
	space := s.Scope(Space)
	if err := space.checkMissing(ctx, client, account, destination); err != nil {
		return err
	}
	now := time.Now()
	if err := s.checkQuota(ctx, client, account, entry.Size, now.UnixMilli()); err != nil {
		return err
	}
	if err := space.makeDirs(ctx, tx, account, path.Dir(destination), 0755); err != nil {
		return err
	}
	entry.Path = destination
	entry.Modified = now
	return space.createFiles(ctx, tx, account, []fileEntry{entry})
}
