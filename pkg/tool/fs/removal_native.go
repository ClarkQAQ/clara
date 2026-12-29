package fs

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"

	"clara/pkg/util/errs"
)

// RemoveAt pins the directory and compares the name to the open file before
// unlinking it. Root.Open also shares delete access on Windows.
func (r Removal) RemoveAt(ctx context.Context, root *os.Root, name string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	info, err := root.Lstat(name)
	if err != nil {
		return err
	}
	if !r.MatchesInfo(info) {
		return errs.New(errs.CodeConflict, "source changed during cleanup")
	}
	if r.IsDir {
		return root.Remove(name)
	}
	file, err := root.Open(name)
	if err != nil {
		return err
	}
	defer file.Close()
	return r.UnlinkFile(ctx, file, func() error {
		opened, err := file.Stat()
		if err != nil {
			return err
		}
		current, err := root.Lstat(name)
		if err != nil {
			return err
		}
		if !os.SameFile(opened, current) || !os.SameFile(info, current) || !r.MatchesInfo(current) {
			return errs.New(errs.CodeConflict, "source replaced during cleanup")
		}
		return root.Remove(name)
	}, func(reader io.Reader, alternate string) error {
		target := name
		if alternate != "" {
			target = filepath.Join(filepath.Dir(name), alternate)
		}
		recovered, err := root.OpenFile(target, os.O_WRONLY|os.O_CREATE|os.O_EXCL, r.Mode.Perm())
		if err != nil {
			return err
		}
		_, err = io.Copy(recovered, reader)
		return errors.Join(err, recovered.Sync(), recovered.Close())
	})
}
