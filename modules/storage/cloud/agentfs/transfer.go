package agentfs

import (
	"context"
	"io/fs"

	"clara/internal/selected/storage/cloud"
	"clara/internal/selected/storage/cloud/agentfs/remote"
	store "clara/internal/store/cloud"
	corefs "clara/pkg/tool/fs"
)

type movingSource struct {
	root string
	*blob.TransferSource
}

func (f Files) DisplayPath(name corefs.Path) string {
	if target, err := f.target(name); err == nil {
		return target.String()
	}
	return name.String()
}

func (f Files) Mkdir(ctx context.Context, name corefs.Path, mode fs.FileMode) error {
	_, err := access(ctx, f, name, func(name string) (struct{}, error) {
		return struct{}{}, f.namespace().Mkdir(ctx, name, mode, false)
	}, func(files corefs.FS, target Target) (struct{}, error) {
		err := corefs.Mkdir(ctx, files, corefs.Path(target.Path), mode)
		if err == nil {
			store.MarkCommittedChange(ctx)
		}
		return struct{}{}, err
	})
	return err
}

func (f Files) RealPath(ctx context.Context, name corefs.Path) (corefs.Path, error) {
	return access(ctx, f, name, func(name string) (corefs.Path, error) {
		return f.accountPath(name), nil
	}, func(files corefs.FS, target Target) (corefs.Path, error) {
		if resolver, ok := files.(interface {
			RealPath(context.Context, corefs.Path) (corefs.Path, error)
		}); ok {
			resolved, err := resolver.RealPath(ctx, corefs.Path(target.Path))
			return target.remotePath(resolved.String()), err
		}
		return target.remotePath(target.Path), nil
	})
}

func (f Files) Rename(ctx context.Context, from, to corefs.Path) error {
	return corefs.New(f).Transfer(ctx, from, to, corefs.TransferOptions{Move: true})
}

func (f Files) RenameNoReplace(ctx context.Context, from, to corefs.Path) error {
	destination, err := f.target(to)
	if err != nil {
		return err
	}
	_, err = access(ctx, f, from, func(name string) (struct{}, error) {
		if destination.Scheme != "local" {
			return struct{}{}, fs.ErrInvalid
		}
		return struct{}{}, f.namespace().Rename(ctx, name, destination.Path)
	}, func(files corefs.FS, source Target) (struct{}, error) {
		if destination.Scheme != source.Scheme || destination.Alias != source.Alias {
			return struct{}{}, fs.ErrInvalid
		}
		err := corefs.RenameNoReplace(ctx, files, corefs.Path(source.Path), corefs.Path(destination.Path))
		if err == nil && source.Path != destination.Path {
			store.MarkCommittedChange(ctx)
		}
		return struct{}{}, err
	})
	return err
}

// Account storage can replace a complete tree atomically and discard staging
// data without putting temporary files in the user's trash.
type accountTransfer struct{ Files }

// Blob storage checksums the stream before normalization and publication.
func (accountTransfer) VerifiedWrites() bool { return true }

func (f accountTransfer) RenameReplacing(ctx context.Context, from, to corefs.Path) error {
	src, err := f.target(from)
	if err != nil {
		return err
	}
	dst, err := f.target(to)
	if err != nil {
		return err
	}
	return localFileError(f.namespace().rename(ctx, src.Path, dst.Path, true))
}

func (f accountTransfer) DiscardTransfer(ctx context.Context, stage corefs.Path) error {
	target, err := f.target(stage)
	if err != nil {
		return err
	}
	n := f.namespace()
	entry, err := n.lookup(target.Path)
	if err != nil {
		return err
	}
	if entry.share != "" {
		return n.Store.DiscardSharedTransfer(ctx, n.Account, entry.share, entry.physical)
	}
	return n.storage(entry).DiscardTransfer(ctx, n.Account, entry.physical)
}

func (f Files) Transfer(ctx context.Context, from, to corefs.Path, opts corefs.TransferOptions) error {
	ctx, closeSession := remote.WithSession(ctx)
	defer closeSession()
	from, err := f.ResolvePath(from.String())
	if err != nil {
		return err
	}
	to, err = f.ResolvePath(to.String())
	if err != nil {
		return err
	}
	source, err := f.target(from)
	if err != nil {
		return err
	}
	destination, err := f.target(to)
	if err != nil {
		return err
	}
	opts.AllowTypeChange = source.Scheme == "container" || destination.Scheme == "container"
	if destination.Path == "/" || isDriveRoot(destination) || opts.Move && (source.Path == "/" || isDriveRoot(source)) {
		return localFileError(fs.ErrPermission)
	}
	if err := f.checkDeviceTransfer(ctx, source, destination, opts.Move); err != nil {
		return err
	}
	n := f.namespace()
	var src, dst mountEntry
	if source.Scheme == "local" {
		src, err = n.lookup(source.Path)
		if err != nil {
			return localFileError(err)
		}
		if opts.Move && src.protected {
			return localFileError(fs.ErrPermission)
		}
	}
	if destination.Scheme == "local" {
		dst, err = n.lookup(destination.Path)
		if err != nil {
			return localFileError(err)
		}
		if dst.protected && (!dst.editable || !opts.Overwrite) {
			return localFileError(fs.ErrPermission)
		}
		if dst.editable && dst.share == "" {
			opts.SingleFile = true
		}
	}
	across := source.Scheme != destination.Scheme || source.Alias != destination.Alias
	if !across && source.Scheme == "container" {
		across, err = f.Devices.Containers.CrossVolume(ctx, f.Account, source.Alias, source.Path, destination.Path)
		if err != nil {
			return err
		}
	}
	if !across && source.Scheme == "local" {
		across = src.scope != dst.scope || src.share != dst.share || src.attachment || src.synthetic
		op := blob.TreeTransfer{Move: opts.Move, Overwrite: opts.Overwrite, SingleFile: opts.SingleFile}
		if src.share != "" && dst.share != "" {
			handled, err := n.Store.SharedTransferTree(ctx, n.Account, src.share, src.physical, dst.share, dst.physical, op)
			if handled || err != nil {
				return localFileError(err)
			}
		} else if !across && src.physical != "/" {
			return localFileError(n.storage(src).TransferTree(ctx, n.Account, src.physical, dst.physical, op))
		}
	}
	if opts.Move && across && source.Scheme == "local" {
		var snapshot *blob.TransferSource
		if src.share != "" {
			snapshot, err = n.Store.PrepareSharedTransferSource(ctx, n.Account, src.share, src.physical)
		} else {
			snapshot, err = n.storage(src).PrepareTransferSource(ctx, n.Account, src.physical)
		}
		if err != nil {
			return localFileError(err)
		}
		f.moving = &movingSource{src.virtual, snapshot}
		opts.CheckSource = func() error { return localFileError(snapshot.Check(ctx)) }
		opts.RemoveSource = func() error { return localFileError(snapshot.Remove(ctx)) }
	}
	var storage corefs.FS = f
	if destination.Scheme == "container" {
		storage = containerTransfer{f}
	}
	if destination.Scheme == "local" {
		storage = accountTransfer{f}
		if dst.editable && dst.share == "" {
			mounted := &mountedTransfer{accountTransfer: accountTransfer{f}, destination: dst}
			defer func() {
				if mounted.body != nil {
					_ = mounted.body.Close()
				}
			}()
			storage = mounted
		}
	}
	return corefs.TransferTree(ctx, storage, from, to, opts, across)
}

func isDriveRoot(target Target) bool {
	return target.Scheme == "device" && len(target.Path) == 3 && target.Path[2] == ':'
}

type containerTransfer struct{ Files }

func (f containerTransfer) RenameReplacing(ctx context.Context, from, to corefs.Path) error {
	src, err := f.target(from)
	if err != nil {
		return err
	}
	dst, err := f.target(to)
	if err != nil {
		return err
	}
	if src.Scheme != "container" || dst.Scheme != "container" || src.Alias != dst.Alias {
		return fs.ErrInvalid
	}
	files, close, err := dst.DeviceFiles(ctx, f.Devices, f.Account)
	if err != nil {
		return err
	}
	defer close()
	target, ok := files.(interface {
		RenameReplacing(context.Context, corefs.Path, corefs.Path) error
	})
	if !ok {
		return fs.ErrInvalid
	}
	err = target.RenameReplacing(ctx, corefs.Path(src.Path), corefs.Path(dst.Path))
	if err == nil {
		store.MarkCommittedChange(ctx)
	}
	return err
}
