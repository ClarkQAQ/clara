package blob

import (
	"context"
	"errors"
	"io/fs"
	"path"
	"strings"
	"time"

	ent "clara/ent/cloud"
)

type TreeTransfer struct {
	Move, Overwrite, SingleFile bool
	replaceType                 bool
}

// TransferTree uses the existing immutable objects and changes the whole tree
// and any replaced destination in one transaction.
func (s *ScopedStore) TransferTree(ctx context.Context, account, from, to string, op TreeTransfer) error {
	return s.transferTree(ctx, account, from, to, op, true, nil)
}

func (s *ScopedStore) transferTree(ctx context.Context, account, from, to string, op TreeTransfer, parents bool, checkSource func(*ent.Client) error) error {
	from, err := s.mutableTree(from)
	if err != nil {
		return err
	}
	to, err = s.mutableTree(to)
	if err != nil {
		return err
	}
	if strings.HasPrefix(to, from+"/") || strings.HasPrefix(from, to+"/") {
		return fs.ErrInvalid
	}
	return s.writeUploads(ctx, account, func(tx *ent.Tx, uploads *[]string) error {
		client := tx.Client()
		if checkSource != nil {
			if err := checkSource(client); err != nil {
				return err
			}
		}
		source, err := s.stat(ctx, client, account, from)
		if err != nil {
			return err
		}
		if op.SingleFile && source.Mode.IsDir() {
			return fs.ErrInvalid
		}
		if from == to {
			return fs.ErrExist
		}
		if parents {
			if err := s.makeDirs(ctx, tx, account, path.Dir(to), 0755); err != nil {
				return err
			}
		} else if err := s.isDirectory(ctx, client, account, path.Dir(to)); err != nil {
			return err
		}
		target, err := s.stat(ctx, client, account, to)
		switch {
		case err == nil:
			if !op.Overwrite {
				return fs.ErrExist
			}
			if source.Mode.IsDir() != target.Mode.IsDir() && !op.replaceType {
				return fs.ErrInvalid
			}
			if err := s.removeTree(ctx, tx, account, target); err != nil {
				return err
			}
		case !errors.Is(err, fs.ErrNotExist):
			return err
		}
		if op.Move {
			return s.renameTree(ctx, tx, account, from, to, uploads)
		}
		entries, err := s.moveEntries(ctx, client, account, from, to)
		if err != nil {
			return err
		}
		if err := s.checkCopyLimits(ctx, entries); err != nil {
			return err
		}
		return s.copyEntries(ctx, tx, account, entries, uploads)
	})
}

// PublishTransfer atomically replaces the old destination with a verified
// staging tree, even when its root has changed type.
func (s *ScopedStore) PublishTransfer(ctx context.Context, account, from, to string) error {
	if !strings.HasPrefix(path.Base(from), ".clara-transfer-") {
		return fs.ErrInvalid
	}
	return s.transferTree(ctx, account, from, to, TreeTransfer{Move: true, Overwrite: true, replaceType: true}, false, nil)
}

// DiscardTransfer removes unpublished staging data without creating trash items.
func (s *ScopedStore) DiscardTransfer(ctx context.Context, account, name string) error {
	if !strings.HasPrefix(path.Base(name), ".clara-transfer-") {
		return fs.ErrInvalid
	}
	return s.writeAccount(ctx, account, true, func(tx *ent.Tx) error {
		entries, err := s.subtreeFiles(ctx, tx.Client(), account, name)
		if err != nil || len(entries) == 0 {
			return err
		}
		if err := s.deleteTree(ctx, tx, account, name); err != nil {
			return err
		}
		return s.releaseBlobs(ctx, tx, fileDigests(entries), time.Now().UnixMilli())
	})
}

func (s *Store) DiscardSharedTransfer(ctx context.Context, actor, id, name string) error {
	return s.withSharedWrite(ctx, actor, id, name, false, func(ctx context.Context, scope *ScopedStore, owner, physical string, _ shareAccess) error {
		return scope.DiscardTransfer(ctx, owner, physical)
	})
}

// SharedTransferTree handles nested grants to the same owner's namespace in
// one transaction. Only transfers across different stores need staging.
func (s *Store) SharedTransferTree(ctx context.Context, actor, fromID, from, toID, to string, op TreeTransfer) (bool, error) {
	var handled bool
	err := s.withSharedWrite(ctx, actor, toID, to, false, func(ctx context.Context, scope *ScopedStore, owner, destination string, access shareAccess) error {
		var checkSource func(*ent.Client) error
		if fromID != toID {
			err := s.db.Read(ctx, func(tx *ent.Tx) error {
				var err error
				access, err = resolveShareFile(ctx, tx.Client(), actor, fromID, op.Move)
				return err
			})
			if err != nil {
				return err
			}
			if access.node.AccountID != owner || Scope(access.node.Namespace) != scope.kind {
				return nil
			}
			// withSharedWrite already rechecks the destination under the owner
			// lock. Also reject a moved or revoked source grant before replacing.
			checkSource = func(client *ent.Client) error {
				current, err := resolveShareFile(ctx, client, actor, fromID, op.Move)
				if err != nil {
					return err
				}
				if current.node.ID != access.node.ID || current.node.AccountID != owner || Scope(current.node.Namespace) != scope.kind || string(current.node.Path) != string(access.node.Path) {
					return ErrVersionConflict
				}
				return nil
			}
		}
		source, err := sharePath(access, from)
		if err != nil {
			return err
		}
		if op.Move && source == string(access.node.Path) {
			return fs.ErrPermission
		}
		handled = true
		return scope.transferTree(ctx, owner, source, destination, op, true, checkSource)
	})
	return handled, err
}
