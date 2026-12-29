// Package host provides native filesystem access with the current user's OS permissions.
// Unlike local, it does not confine access to a workspace root.
package host

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"

	corefs "clara/pkg/tool/fs"
	"clara/pkg/util/errs"
)

const writeTempPrefix = ".clara-core-write-"

type FS struct {
	cwd     string
	staging sync.Map // Native paths of writes in progress.
}

func New(cwd string) (*FS, error) {
	value, err := filepath.Abs(cwd)
	if err != nil {
		return nil, err
	}
	value, err = filepath.EvalSymlinks(value)
	if err != nil {
		return nil, mapError(err)
	}
	info, err := os.Stat(value)
	if err != nil {
		return nil, mapError(err)
	}
	if !info.IsDir() {
		return nil, errs.New(errs.CodeInvalidArgument, "working directory is not a directory")
	}
	return &FS{cwd: value}, nil
}

func (f *FS) ResolvePath(value string) (corefs.Path, error) {
	if strings.IndexByte(value, 0) >= 0 {
		return "", errs.New(errs.CodeInvalidArgument, "invalid path")
	}
	native, err := resolveNative(f.cwd, value)
	if err != nil {
		return "", err
	}
	return corefs.Path(filepath.ToSlash(native)), nil
}

func (f *FS) native(ctx context.Context, p corefs.Path) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	resolved, err := f.ResolvePath(p.String())
	return filepath.FromSlash(resolved.String()), err
}

// RealPath resolves existing parents as well as existing file symlinks.
func (f *FS) RealPath(ctx context.Context, p corefs.Path) (corefs.Path, error) {
	value, err := f.native(ctx, p)
	if err != nil {
		return "", err
	}
	var missing []string
	for {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		resolved, err := filepath.EvalSymlinks(value)
		if err == nil {
			for i := len(missing) - 1; i >= 0; i-- {
				resolved = filepath.Join(resolved, missing[i])
			}
			return corefs.Path(filepath.ToSlash(resolved)), nil
		}
		if !errors.Is(err, os.ErrNotExist) || filepath.Dir(value) == value {
			return "", mapError(err)
		}
		missing = append(missing, filepath.Base(value))
		value = filepath.Dir(value)
	}
}

func (f *FS) Stat(ctx context.Context, p corefs.Path) (corefs.Entry, error) {
	value, err := f.native(ctx, p)
	if err != nil {
		return corefs.Entry{}, err
	}
	info, err := os.Lstat(value)
	if err != nil {
		return corefs.Entry{}, mapError(err)
	}
	return corefs.Entry{Path: corefs.Path(filepath.ToSlash(value)), Name: info.Name(), Size: info.Size(), Mode: info.Mode(), ModTime: info.ModTime(), IsDir: info.IsDir(), IsLink: isLink(info)}, nil
}

func (f *FS) ReadDir(ctx context.Context, p corefs.Path) ([]corefs.Entry, error) {
	var result []corefs.Entry
	err := f.ReadDirBatches(ctx, p, func(entries []corefs.Entry) error {
		result = append(result, entries...)
		return nil
	})
	return result, err
}

// ReadDirBatches lets the device send directory entries while the directory is open.
func (f *FS) ReadDirBatches(ctx context.Context, p corefs.Path, visit func([]corefs.Entry) error) error {
	value, err := f.native(ctx, p)
	if err != nil {
		return err
	}
	dir, err := os.Open(value)
	if err != nil {
		return mapError(err)
	}
	defer dir.Close()
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		// Batch metadata to keep individual device messages small without limiting the directory.
		entries, err := dir.ReadDir(256)
		if err != nil && err != io.EOF {
			return mapError(err)
		}
		if len(entries) == 0 {
			return nil
		}
		out := make([]corefs.Entry, 0, len(entries))
		for _, entry := range entries {
			path := filepath.Join(value, entry.Name())
			staging := strings.HasPrefix(entry.Name(), writeTempPrefix)
			if staging {
				if _, active := f.staging.Load(path); active {
					continue
				}
			}
			info, err := entry.Info()
			// A cancelled upload may have already removed its staging file.
			if staging && errors.Is(err, os.ErrNotExist) {
				continue
			}
			if err != nil {
				return mapError(err)
			}
			out = append(out, corefs.Entry{Path: corefs.Path(filepath.ToSlash(path)), Name: entry.Name(), Size: info.Size(), Mode: info.Mode(), ModTime: info.ModTime(), IsDir: info.IsDir(), IsLink: isLink(info)})
		}
		if len(out) == 0 {
			continue
		}
		if err := visit(out); err != nil {
			return err
		}
	}
}

func (f *FS) Open(ctx context.Context, p corefs.Path) (io.ReadCloser, error) {
	value, err := f.native(ctx, p)
	if err != nil {
		return nil, err
	}
	file, err := os.Open(value)
	return file, mapError(err)
}

func (f *FS) ReadFile(ctx context.Context, p corefs.Path, limit int64) ([]byte, error) {
	data, err := corefs.ReadStream(ctx, f, p, limit)
	return data, mapError(err)
}

func (f *FS) ReadAt(ctx context.Context, p corefs.Path, offset, limit int64) ([]byte, error) {
	if offset < 0 || limit < 0 {
		return nil, errs.New(errs.CodeInvalidArgument, "invalid read range")
	}
	value, err := f.native(ctx, p)
	if err != nil {
		return nil, err
	}
	file, err := os.Open(value)
	if err != nil {
		return nil, mapError(err)
	}
	defer file.Close()
	data, err := io.ReadAll(io.NewSectionReader(file, offset, limit))
	return data, mapError(err)
}

func (f *FS) WriteFile(ctx context.Context, p corefs.Path, data []byte, options corefs.WriteOptions) (corefs.Entry, error) {
	return f.WriteStream(ctx, p, bytes.NewReader(data), options)
}

func (f *FS) WriteStream(ctx context.Context, p corefs.Path, reader io.Reader, options corefs.WriteOptions) (corefs.Entry, error) {
	value, err := f.native(ctx, p)
	if err != nil {
		return corefs.Entry{}, err
	}
	mode := options.Mode.Perm()
	if mode == 0 {
		mode = 0o644
	}
	if options.Overwrite {
		info, err := os.Lstat(value)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return corefs.Entry{}, mapError(err)
		}
		if err == nil && isLink(info) {
			target, err := filepath.EvalSymlinks(value)
			if err != nil {
				return corefs.Entry{}, mapError(err)
			}
			actual, err := os.Stat(target)
			if err != nil {
				return corefs.Entry{}, mapError(err)
			}
			value, mode = target, actual.Mode().Perm()
		}
	}
	if options.CreateDirs {
		if err := os.MkdirAll(filepath.Dir(value), 0o755); err != nil {
			return corefs.Entry{}, mapError(err)
		}
	}
	temp := filepath.Join(filepath.Dir(value), writeTempPrefix+rand.Text())
	f.staging.Store(temp, struct{}{})
	defer f.staging.Delete(temp)
	file, err := os.OpenFile(temp, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return corefs.Entry{}, mapError(err)
	}
	defer os.Remove(temp)
	writeErr := file.Chmod(mode)
	if writeErr == nil {
		_, writeErr = io.Copy(file, reader)
	}
	if writeErr == nil {
		writeErr = file.Sync()
	}
	if err := errors.Join(writeErr, file.Close(), ctx.Err()); err != nil {
		return corefs.Entry{}, mapError(err)
	}
	if options.Overwrite {
		err = os.Rename(temp, value)
	} else {
		err = os.Link(temp, value)
	}
	if err != nil {
		return corefs.Entry{}, mapError(err)
	}
	return f.Stat(ctx, p)
}

func (f *FS) MkdirAll(ctx context.Context, p corefs.Path, mode fs.FileMode) error {
	value, err := f.native(ctx, p)
	if err != nil {
		return err
	}
	if mode == 0 {
		mode = 0o755
	}
	return mapError(os.MkdirAll(value, mode))
}

func (f *FS) Remove(ctx context.Context, p corefs.Path, options corefs.RemoveOptions) error {
	value, err := f.native(ctx, p)
	if err != nil {
		return err
	}
	if err := ensureNotVolumeRoot(value); err != nil {
		return err
	}
	if options.Recursive {
		return mapError(os.RemoveAll(value))
	}
	return mapError(os.Remove(value))
}

func (f *FS) RemoveVerified(ctx context.Context, p corefs.Path, expected corefs.Removal) error {
	value, err := f.native(ctx, p)
	if err != nil {
		return err
	}
	if err := ensureNotVolumeRoot(value); err != nil {
		return err
	}
	parent, err := os.OpenRoot(filepath.Dir(value))
	if err != nil {
		return mapError(err)
	}
	defer parent.Close()
	return mapError(expected.RemoveAt(ctx, parent, filepath.Base(value)))
}

func (f *FS) Mkdir(ctx context.Context, p corefs.Path, mode fs.FileMode) error {
	value, err := f.native(ctx, p)
	if err != nil {
		return err
	}
	return mapError(os.Mkdir(value, mode))
}

func (f *FS) Rename(ctx context.Context, from, to corefs.Path) error {
	return f.rename(ctx, from, to, os.Rename)
}

func (f *FS) RenameNoReplace(ctx context.Context, from, to corefs.Path) error {
	return f.rename(ctx, from, to, renameNoReplace)
}

func (f *FS) rename(ctx context.Context, from, to corefs.Path, move func(string, string) error) error {
	source, err := f.native(ctx, from)
	if err != nil {
		return err
	}
	target, err := f.native(ctx, to)
	if err != nil {
		return err
	}
	for _, value := range []string{source, target} {
		if err := ensureNotVolumeRoot(value); err != nil {
			return err
		}
	}
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		return mapError(err)
	}
	return mapError(move(source, target))
}

func ensureNotVolumeRoot(value string) error {
	if filepath.Dir(value) == value || strings.TrimRight(value, string(filepath.Separator)) == filepath.VolumeName(value) {
		return errs.New(errs.CodeForbidden, "the filesystem root cannot be removed or renamed")
	}
	return nil
}

func mapError(err error) error {
	switch {
	case errors.Is(err, os.ErrNotExist):
		return errs.Wrap(errs.CodeNotFound, "path not found", err)
	case errors.Is(err, os.ErrPermission):
		return errs.Wrap(errs.CodeForbidden, "permission denied", err)
	case errors.Is(err, os.ErrExist):
		return errs.Wrap(errs.CodeConflict, "path already exists", err)
	default:
		return err
	}
}

func (f *FS) RestoreTransfer(ctx context.Context, from, to corefs.Path) error {
	return f.RenameNoReplace(ctx, from, to)
}

var _ corefs.FS = (*FS)(nil)
