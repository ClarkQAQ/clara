package fs

import (
	"context"
	"errors"
	"io"
	"io/fs"

	"clara/pkg/util/errs"
)

// WriteStream lets backends ingest a file without buffering the whole body.
func WriteStream(ctx context.Context, storage FS, name Path, r io.Reader, options WriteOptions) (Entry, error) {
	if writer, ok := storage.(interface {
		WriteStream(context.Context, Path, io.Reader, WriteOptions) (Entry, error)
	}); ok {
		return writer.WriteStream(ctx, name, r, options)
	}
	data, err := io.ReadAll(r)
	if err != nil {
		return Entry{}, err
	}
	return storage.WriteFile(ctx, name, data, options)
}

func missing(err error) bool {
	return errors.Is(err, fs.ErrNotExist) || errs.IsCode(err, errs.CodeNotFound)
}

func requireMissing(ctx context.Context, storage FS, name Path) error {
	_, err := storage.Stat(ctx, name)
	if missing(err) {
		return nil
	}
	if err == nil {
		return errs.New(errs.CodeConflict, "destination already exists: "+name.String())
	}
	return err
}

// Mkdir creates exactly one directory. MkdirAll creates missing ancestors.
func Mkdir(ctx context.Context, storage FS, name Path, mode fs.FileMode) error {
	if creator, ok := storage.(interface {
		Mkdir(context.Context, Path, fs.FileMode) error
	}); ok {
		return creator.Mkdir(ctx, name, mode)
	}
	if err := requireMissing(ctx, storage, name); err != nil {
		return err
	}
	parent, err := storage.Stat(ctx, name.Dir())
	if err != nil {
		return err
	}
	if !parent.IsDir {
		return errs.New(errs.CodeInvalidArgument, "parent is not a directory")
	}
	return storage.MkdirAll(ctx, name, mode)
}

func RenameNoReplace(ctx context.Context, storage FS, from, to Path) error {
	if mover, ok := storage.(interface {
		RenameNoReplace(context.Context, Path, Path) error
	}); ok {
		return mover.RenameNoReplace(ctx, from, to)
	}
	if err := requireMissing(ctx, storage, to); err != nil {
		return err
	}
	return storage.Rename(ctx, from, to)
}
