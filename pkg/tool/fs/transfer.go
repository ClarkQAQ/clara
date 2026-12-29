package fs

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"strings"

	"clara/pkg/util/errs"
)

// ErrOutcomeUnknown means a transport lost confirmation of a mutation.
var ErrOutcomeUnknown = errors.New("operation outcome unknown")

type TransferOptions struct {
	Move, Overwrite, SingleFile bool
	AllowTypeChange             bool
	// CheckSource validates a pinned snapshot before publication. RemoveSource
	// must repeat the check and commit the removal in the same transaction.
	CheckSource  func() error
	RemoveSource func() error
}

// Copy copies a file or directory to a new destination.
func (s *Service) Copy(ctx context.Context, source, destination Path) error {
	return s.Transfer(ctx, source, destination, TransferOptions{})
}

// CopyFile copies a single file without traversing a directory source.
func (s *Service) CopyFile(ctx context.Context, source, destination Path) error {
	return s.Transfer(ctx, source, destination, TransferOptions{SingleFile: true})
}

func (s *Service) Transfer(ctx context.Context, from, to Path, opts TransferOptions) error {
	if from == "" || to == "" {
		return errs.New(errs.CodeInvalidArgument, "source and destination paths are required")
	}
	from, err := ResolvePath(s.FS, from.String())
	if err != nil {
		return err
	}
	to, err = ResolvePath(s.FS, to.String())
	if err != nil {
		return err
	}
	if from == to {
		return errs.New(errs.CodeConflict, "source and destination are the same")
	}
	if backend, ok := s.FS.(interface {
		Transfer(context.Context, Path, Path, TransferOptions) error
	}); ok {
		return backend.Transfer(ctx, from, to, opts)
	}
	return TransferTree(ctx, s.FS, from, to, opts, false)
}

func overlapping(from, to Path) bool {
	a, b := strings.TrimSuffix(from.String(), "/"), strings.TrimSuffix(to.String(), "/")
	return a == b || strings.HasPrefix(a, b+"/") || strings.HasPrefix(b, a+"/")
}

func display(storage FS, name Path) string {
	if formatter, ok := storage.(interface{ DisplayPath(Path) string }); ok {
		return formatter.DisplayPath(name)
	}
	return name.String()
}

func checkPaths(ctx context.Context, storage FS, from, to Path, resolve bool) error {
	if host, ok := storage.(interface {
		RealPath(context.Context, Path) (Path, error)
	}); ok && resolve && !overlapping(from, to) {
		var err error
		from, err = host.RealPath(ctx, from)
		if err != nil {
			return err
		}
		to, err = host.RealPath(ctx, to)
		if err != nil {
			return err
		}
	}
	if from == to {
		return errs.New(errs.CodeConflict, "source and destination are the same")
	}
	if overlapping(from, to) {
		return errs.New(errs.CodeInvalidArgument, "source and destination overlap")
	}
	return nil
}

// TransferTree stages copies and cross-device moves next to their destination.
// Native moves keep the source identity and can rename symbolic links.
func TransferTree(ctx context.Context, storage FS, from, to Path, opts TransferOptions, across bool) (result error) {
	src, err := storage.Stat(ctx, from)
	if err != nil {
		return err
	}
	if opts.SingleFile && src.IsDir {
		return errs.New(errs.CodeInvalidArgument, "copy requires a single file")
	}
	if src.IsLink && (!opts.Move || across) {
		return errs.New(errs.CodeUnsupported, "cannot copy symbolic link: "+display(storage, from))
	}
	dst, err := storage.Stat(ctx, to)
	exists := err == nil
	if err != nil && !missing(err) {
		return err
	}
	if exists {
		if !opts.Overwrite {
			return errs.New(errs.CodeConflict, "destination already exists: "+display(storage, to))
		}
		if src.IsDir != dst.IsDir && !opts.AllowTypeChange || src.IsLink != dst.IsLink {
			return errs.New(errs.CodeConflict, "source and destination have different types")
		}
	}
	if err := checkPaths(ctx, storage, from, to, !across && !src.IsLink); err != nil {
		return err
	}
	if opts.Move && !across {
		_, err := publish(ctx, storage, from, to, exists, "")
		return err
	}

	stage := sibling(to, ".clara-transfer-")
	transfer := treeCopy{FS: storage, stage: stage, verify: opts.Move}
	if opts.Move && opts.RemoveSource == nil {
		transfer.manifest = make(sourceManifest)
	}
	if destination, ok := storage.(interface{ VerifiedWrites() bool }); ok && destination.VerifiedWrites() {
		transfer.verify = false
	}
	var published bool
	defer func() {
		if !transfer.started || published {
			return
		}
		if errors.Is(result, ErrOutcomeUnknown) {
			result = fmt.Errorf("verify destination %s and staging path %s before continuing: %w", display(storage, to), display(storage, stage), result)
			return
		}
		cleanup := context.WithoutCancel(ctx)
		var err error
		if backend, ok := storage.(interface {
			DiscardTransfer(context.Context, Path) error
		}); ok {
			err = backend.DiscardTransfer(cleanup, stage)
		} else {
			err = storage.Remove(cleanup, stage, RemoveOptions{Recursive: true})
		}
		if err != nil && !missing(err) {
			result = errors.Join(result, fmt.Errorf("check staging path %s: %w", display(storage, stage), err))
		}
	}()
	if err := transfer.copyEntry(ctx, src, stage); err != nil {
		return err
	}
	if transfer.manifest != nil {
		if err := transfer.manifest.check(ctx, storage, from, from); err != nil {
			return err
		}
	}
	if opts.CheckSource != nil {
		if err := opts.CheckSource(); err != nil {
			return err
		}
	}
	published, err = publish(ctx, storage, stage, to, exists, from)
	if err != nil {
		if opts.Move {
			return fmt.Errorf("source %s retained: %w", display(storage, from), err)
		}
		return err
	}
	if !opts.Move {
		return nil
	}
	if opts.RemoveSource != nil {
		err = opts.RemoveSource()
	} else {
		err = transfer.manifest.retire(ctx, storage, from)
	}
	if err != nil {
		return fmt.Errorf("destination %s published, source cleanup incomplete at %s: %w", display(storage, to), display(storage, from), err)
	}
	return nil
}

// Keep the slash on drive roots and preserve UNC prefixes.
func parentPrefix(target Path) Path {
	return target[:strings.LastIndexByte(target.String(), '/')+1]
}

func sibling(target Path, prefix string) Path {
	return parentPrefix(target) + Path(prefix+rand.Text())
}

func publish(ctx context.Context, storage FS, from, to Path, replace bool, original Path) (bool, error) {
	if err := ctx.Err(); err != nil {
		return false, err
	}
	if !replace {
		if err := RenameNoReplace(ctx, storage, from, to); err != nil {
			return false, fmt.Errorf("publishing %s to %s: %w", display(storage, from), display(storage, to), err)
		}
		return true, nil
	}
	if backend, ok := storage.(interface {
		RenameReplacing(context.Context, Path, Path) error
	}); ok {
		err := backend.RenameReplacing(ctx, from, to)
		return err == nil, err
	}
	backup := sibling(to, ".clara-backup-")
	if err := RenameNoReplace(ctx, storage, to, backup); err != nil {
		return false, fmt.Errorf("could not back up %s to %s: %w", display(storage, to), display(storage, backup), err)
	}
	// Different device IDs, aliases or case spellings can refer to the same
	// tree. Never discard a backup that took the source with it.
	var err error
	if original != "" {
		if _, err = storage.Stat(ctx, original); err != nil {
			err = fmt.Errorf("source %s unavailable after backing up %s: %w", display(storage, original), display(storage, to), err)
		}
	}
	if err == nil {
		err = RenameNoReplace(ctx, storage, from, to)
	}
	if err != nil {
		if errors.Is(err, ErrOutcomeUnknown) {
			return false, fmt.Errorf("verify %s, destination %s and original at %s: %w", display(storage, from), display(storage, to), display(storage, backup), err)
		}
		if restore := RenameNoReplace(context.WithoutCancel(ctx), storage, backup, to); restore != nil {
			return false, errors.Join(err, fmt.Errorf("verify destination %s and original at %s: %w", display(storage, to), display(storage, backup), restore))
		}
		return false, err
	}
	if err := storage.Remove(ctx, backup, RemoveOptions{Recursive: true}); err != nil {
		return true, fmt.Errorf("destination %s published, original cleanup incomplete at %s: %w", display(storage, to), display(storage, backup), err)
	}
	return true, nil
}
