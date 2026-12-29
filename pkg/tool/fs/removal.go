package fs

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"time"

	"clara/pkg/util/errs"
)

// Removal identifies the bytes and metadata observed while copying one entry.
type Removal struct {
	Size    int64             `json:"size"`
	Mode    fs.FileMode       `json:"mode"`
	ModTime time.Time         `json:"modified_at"`
	IsDir   bool              `json:"is_dir"`
	Digest  [sha256.Size]byte `json:"digest"`
}

// Matches ignores directory sizes and timestamps because retiring children
// changes both. Removing a directory must still require it to be empty.
func (r Removal) Matches(current Entry) bool {
	if current.IsLink || current.Mode != r.Mode || current.IsDir != r.IsDir {
		return false
	}
	return r.IsDir || current.Mode.IsRegular() && current.Size == r.Size && current.ModTime.Equal(r.ModTime)
}

func (r Removal) MatchesInfo(info fs.FileInfo) bool {
	return r.Matches(Entry{Size: info.Size(), Mode: info.Mode(), ModTime: info.ModTime(), IsDir: info.IsDir(), IsLink: info.Mode()&fs.ModeSymlink != 0})
}

// RemoveVerified retires one detached entry, never an entire subtree.
func RemoveVerified(ctx context.Context, storage FS, name Path, expected Removal) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if remover, ok := storage.(interface {
		RemoveVerified(context.Context, Path, Removal) error
	}); ok {
		return remover.RemoveVerified(ctx, name, expected)
	}
	return errs.New(errs.CodeUnsupported, "verified removal unavailable")
}

type removalFile interface {
	io.ReadSeeker
	Stat() (fs.FileInfo, error)
}

// UnlinkFile keeps a single handle open across unlink. A writer can still
// change the detached file through a previously opened handle. Re-read that
// same object, even on cancellation, and recover late writes without replacing
// anything created at its old name.
func (r Removal) UnlinkFile(ctx context.Context, file removalFile, unlink func() error, restore func(io.Reader, string) error) error {
	if err := r.verify(ctx, file); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := unlink(); err != nil {
		return err
	}
	err := r.verify(context.WithoutCancel(ctx), file)
	if err == nil {
		return nil
	}
	recoverAt := func(alternate string) error {
		if _, seekErr := file.Seek(0, io.SeekStart); seekErr != nil {
			return seekErr
		}
		// Hide WriterTo. Some implementations stat the original name.
		return restore(struct{ io.Reader }{file}, alternate)
	}
	restoreErr := recoverAt("")
	if errors.Is(restoreErr, fs.ErrExist) {
		alternate := ".clara-moved-" + rand.Text()
		if restoreErr = recoverAt(alternate); restoreErr == nil {
			// The detached name now belongs to another writer. Its contents
			// cannot be moved back to the public name as compensation.
			return fmt.Errorf("recovery name reoccupied, late writes saved in sibling %s: %w", alternate, errors.Join(ErrOutcomeUnknown, err))
		}
	}
	if restoreErr != nil {
		return fmt.Errorf("source unlinked, recovery unconfirmed: %w", errors.Join(ErrOutcomeUnknown, err, restoreErr))
	}
	return fmt.Errorf("recovered source after unlink: %w", err)
}

func (r Removal) verify(ctx context.Context, file removalFile) error {
	if _, err := file.Seek(0, io.SeekStart); err != nil {
		return err
	}
	hash := sha256.New()
	n, err := io.Copy(hash, &transferReader{ctx: ctx, r: file})
	if err != nil {
		return err
	}
	info, err := file.Stat()
	if err != nil {
		return err
	}
	if !r.MatchesInfo(info) || n != r.Size || [sha256.Size]byte(hash.Sum(nil)) != r.Digest {
		return errs.New(errs.CodeConflict, "source content changed during cleanup")
	}
	return nil
}
