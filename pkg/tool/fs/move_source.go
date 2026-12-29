package fs

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"clara/pkg/util/errs"
)

type sourceManifest map[Path]Removal

// Walk the actual tree, including new children. Directory timestamps alone
// cannot detect additions on filesystems with coarse timestamp resolution.
func (m sourceManifest) check(ctx context.Context, storage FS, from, root Path) error {
	entry, err := storage.Stat(ctx, root)
	if err != nil {
		return err
	}
	seen := make(map[Path]struct{}, len(m))
	var check func(Path, Entry) error
	check = func(name Path, current Entry) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		item, found := m[name]
		_, duplicate := seen[name]
		if !found || duplicate || !item.Matches(current) || current.Size != item.Size || !current.ModTime.Equal(item.ModTime) {
			return errs.New(errs.CodeConflict, "source changed during transfer: "+display(storage, name))
		}
		seen[name] = struct{}{}
		if !current.IsDir {
			return item.verifyContent(ctx, storage, current.Path)
		}
		return visitDirectory(ctx, storage, current.Path, func(child Entry) error {
			return check(name+"/"+Path(child.Name), child)
		})
	}
	if err := check(from, entry); err != nil {
		return err
	}
	if len(seen) != len(m) {
		return errs.New(errs.CodeConflict, "source entries disappeared during transfer: "+display(storage, from))
	}
	return ctx.Err()
}

// Isolate the original tree with one rename. Cleanup never touches its old
// name and never recursively removes a directory that might have new entries.
func (m sourceManifest) retire(ctx context.Context, storage FS, from Path) error {
	if atomic, ok := storage.(interface {
		RetireTransfer(context.Context, Path, map[Path]Removal) (bool, error)
	}); ok {
		if handled, err := atomic.RetireTransfer(ctx, from, m); handled || err != nil {
			return err
		}
	}
	recovery := sibling(from, ".clara-moved-")
	if err := RenameNoReplace(ctx, storage, from, recovery); err != nil {
		if errors.Is(err, ErrOutcomeUnknown) {
			return fmt.Errorf("verify both %s and %s before continuing: %w", display(storage, from), display(storage, recovery), err)
		}
		return err
	}
	// Validate the whole directory before touching any child. Single files
	// are checked through the handle held by RemoveVerified.
	if m[from].IsDir {
		if err := m.check(ctx, storage, from, recovery); err != nil {
			return restoreSource(ctx, storage, recovery, from, err)
		}
	}
	if _, err := storage.Stat(ctx, from); !missing(err) {
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return restoreSource(ctx, storage, recovery, from, err)
		}
		if err == nil {
			err = errs.New(errs.CodeConflict, "another entry now occupies the source path")
		}
		return fmt.Errorf("verify recovery path %s: %w", display(storage, recovery), err)
	}
	// Reverse lexical order always visits children before their parents.
	names := slices.Sorted(maps.Keys(m))
	for i, name := range slices.Backward(names) {
		target := recovery + Path(strings.TrimPrefix(name.String(), from.String()))
		item := m[name]
		var err error
		if name != from {
			err = retireChild(ctx, storage, target, item)
		} else {
			err = RemoveVerified(ctx, storage, target, item)
		}
		if err != nil {
			if !m[from].IsDir {
				return restoreSource(ctx, storage, recovery, from, err)
			}
			return fmt.Errorf("verify %s under %s (%d of %d entries confirmed removed): %w", display(storage, target), display(storage, recovery), len(names)-1-i, len(names), err)
		}
	}
	return nil
}

// An existing directory handle can still replace a child at its known name.
// Detach that name too, leaving any new child for the empty-directory check.
func retireChild(ctx context.Context, storage FS, name Path, item Removal) error {
	detached := sibling(name, ".clara-moved-")
	if err := RenameNoReplace(ctx, storage, name, detached); err != nil {
		return fmt.Errorf("detaching %s to %s: %w", display(storage, name), display(storage, detached), err)
	}
	if err := RemoveVerified(ctx, storage, detached, item); err != nil {
		return restoreSource(ctx, storage, detached, name, err)
	}
	return nil
}

func restoreSource(ctx context.Context, storage FS, recovery, from Path, err error) error {
	if !errors.Is(err, ErrOutcomeUnknown) {
		restore := RestoreTransfer(context.WithoutCancel(ctx), storage, recovery, from)
		if restore == nil {
			return fmt.Errorf("restored %s: %w", display(storage, from), err)
		}
		err = errors.Join(err, restore)
	}
	return fmt.Errorf("verify recovery path %s: %w", display(storage, recovery), err)
}

// RestoreTransfer requires an atomic no-replace operation. A stat followed by
// a plain rename could overwrite a new file created at the original name.
func RestoreTransfer(ctx context.Context, storage FS, from, to Path) error {
	if restorer, ok := storage.(interface {
		RestoreTransfer(context.Context, Path, Path) error
	}); ok {
		return restorer.RestoreTransfer(ctx, from, to)
	}
	return errs.New(errs.CodeUnsupported, "atomic source restoration unavailable")
}
