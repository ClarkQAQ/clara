package sftp

import (
	"context"
	"errors"
	"io"
	"os"
	"path"

	clarafs "clara/pkg/tool/fs"
	"clara/pkg/util/errs"
)

func (s *FS) RemoveVerified(ctx context.Context, name clarafs.Path, expected clarafs.Removal) error {
	if err := clarafs.EnsureNotRoot(name); err != nil {
		return err
	}
	target, err := s.remote(ctx, name, false)
	if err != nil {
		return err
	}
	check := func() error {
		if err := ctx.Err(); err != nil {
			return err
		}
		info, err := s.client.Lstat(target)
		if err != nil {
			return mapError(err)
		}
		if !expected.MatchesInfo(info) {
			return errs.New(errs.CodeConflict, "remote source changed during cleanup")
		}
		return ctx.Err()
	}
	if err := check(); err != nil {
		return err
	}
	if expected.IsDir {
		return mapError(s.client.RemoveDirectory(target))
	}
	file, err := s.client.Open(target)
	if err != nil {
		return mapError(err)
	}
	defer file.Close()
	return expected.UnlinkFile(ctx, file, func() error {
		if err := check(); err != nil {
			return err
		}
		return mapError(s.client.Remove(target))
	}, func(reader io.Reader, alternate string) error {
		// Use exclusive creation, since v3 RENAME can replace another writer's file.
		dest := target
		if alternate != "" {
			dest = path.Join(path.Dir(target), alternate)
		}
		out, err := s.client.OpenFile(dest, os.O_WRONLY|os.O_CREATE|os.O_EXCL)
		if err != nil {
			if _, statErr := s.client.Lstat(dest); statErr == nil {
				return os.ErrExist
			}
			return mapError(err)
		}
		_, err = io.Copy(out, reader)
		return errors.Join(err, out.Chmod(expected.Mode.Perm()), out.Close())
	})
}
