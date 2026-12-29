package fs

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"

	"clara/pkg/util/errs"
)

type treeCopy struct {
	FS
	stage    Path
	started  bool
	verify   bool
	manifest sourceManifest
}

func (t *treeCopy) copyEntry(ctx context.Context, src Entry, target Path) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	item := Removal{Size: src.Size, Mode: src.Mode, ModTime: src.ModTime, IsDir: src.IsDir}
	switch {
	case src.IsLink:
		return errs.New(errs.CodeUnsupported, "cannot copy symbolic link: "+display(t.FS, src.Path))
	case src.IsDir:
		if target == t.stage {
			parent := parentPrefix(target)
			if _, err := t.Stat(ctx, parent); missing(err) {
				if err := t.MkdirAll(ctx, parent, 0755); err != nil {
					return err
				}
			} else if err != nil {
				return err
			}
		}
		// Never merge distinct source directories on a case-folding destination.
		if err := Mkdir(ctx, t.FS, target, src.Mode.Perm()|0700); err != nil {
			if errors.Is(err, ErrOutcomeUnknown) {
				t.started = true
			}
			return err
		}
		t.started = true
		if err := visitDirectory(ctx, t.FS, src.Path, func(child Entry) error {
			// A second alias or case-insensitive path may expose our own staging directory.
			if child.Name == t.stage.Base() {
				return errs.New(errs.CodeInvalidArgument, "source and destination overlap")
			}
			return t.copyEntry(ctx, child, target+"/"+Path(child.Name))
		}); err != nil {
			return err
		}
	case src.Mode.IsRegular():
		source, err := t.Open(ctx, src.Path)
		if err != nil {
			return err
		}
		reader := &transferReader{ctx: ctx, r: source}
		var body io.Reader = reader
		hash := sha256.New()
		if t.manifest != nil || t.verify {
			body = io.TeeReader(reader, hash)
		}
		_, err = WriteStream(ctx, t.FS, target, body, WriteOptions{Mode: src.Mode.Perm(), CreateDirs: target == t.stage})
		if err == nil || errors.Is(err, ErrOutcomeUnknown) {
			t.started = true
		}
		if err := errors.Join(err, source.Close()); err != nil {
			return fmt.Errorf("copying %s: %w", display(t.FS, src.Path), err)
		}
		if reader.n != src.Size {
			return errs.New(errs.CodeConflict, "source file size changed while copying: "+display(t.FS, src.Path))
		}
		if t.manifest != nil || t.verify {
			item.Digest = [sha256.Size]byte(hash.Sum(nil))
		}
		if t.verify {
			if err := item.verifyContent(ctx, t.FS, target); err != nil {
				return fmt.Errorf("destination verification failed for %s: %w", display(t.FS, src.Path), err)
			}
		}
	default:
		return errs.New(errs.CodeUnsupported, "cannot copy special file: "+display(t.FS, src.Path))
	}
	if t.manifest != nil {
		t.manifest[src.Path] = item
	}
	return nil
}

type transferReader struct {
	ctx context.Context
	r   io.Reader
	n   int64
}

func (r *transferReader) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	n, err := r.r.Read(p)
	r.n += int64(n)
	return n, err
}

func (item Removal) verifyContent(ctx context.Context, storage FS, name Path) error {
	reader, err := storage.Open(ctx, name)
	if err != nil {
		return err
	}
	hash := sha256.New()
	_, err = io.Copy(hash, &transferReader{ctx: ctx, r: reader})
	if err := errors.Join(err, reader.Close()); err != nil {
		return err
	}
	if [sha256.Size]byte(hash.Sum(nil)) != item.Digest {
		return errs.New(errs.CodeConflict, "content changed during transfer: "+display(storage, name))
	}
	return nil
}

func visitDirectory(ctx context.Context, storage FS, root Path, visit func(Entry) error) error {
	if batches, ok := storage.(interface {
		ReadDirBatches(context.Context, Path, func([]Entry) error) error
	}); ok {
		return batches.ReadDirBatches(ctx, root, func(entries []Entry) error {
			for _, entry := range entries {
				if err := visit(entry); err != nil {
					return err
				}
			}
			return nil
		})
	}
	if pager, ok := storage.(interface {
		ReadDirPage(context.Context, Path, int, int) ([]Entry, int, bool, error)
	}); ok {
		for offset := 0; ; {
			entries, total, handled, err := pager.ReadDirPage(ctx, root, offset, 256)
			if err != nil {
				return err
			}
			if !handled {
				break
			}
			for _, entry := range entries {
				if err := visit(entry); err != nil {
					return err
				}
			}
			offset += len(entries)
			if offset >= total {
				return nil
			}
			if len(entries) == 0 {
				return io.ErrUnexpectedEOF
			}
		}
	}
	entries, err := storage.ReadDir(ctx, root)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if err := visit(entry); err != nil {
			return err
		}
	}
	return nil
}
