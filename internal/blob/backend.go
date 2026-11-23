package blob

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"

	"clara-cloud/internal/config"
)

type backend interface {
	put(context.Context, string, []byte) error
	read(context.Context, string, int64) ([]byte, error)
	open(context.Context, string) (io.ReadCloser, error)
	openRange(ctx context.Context, key string, size, offset, length int64) (io.ReadCloser, error)
	putStream(context.Context, string, io.ReadSeeker, int64, string, string) error
	remove(context.Context, string) error
}

type local struct{ root string }

func (l local) name(key string) string { return filepath.Join(l.root, key[:2], key[2:]) }

func (l local) put(ctx context.Context, key string, body []byte) error {
	return l.putStream(ctx, key, bytes.NewReader(body), int64(len(body)), "", "")
}

func (l local) putStream(ctx context.Context, key string, body io.ReadSeeker, size int64, _, _ string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	name := l.name(key)
	if err := os.MkdirAll(filepath.Dir(name), 0700); err != nil {
		return err
	}
	file, err := os.CreateTemp(filepath.Dir(name), ".upload-")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	n, writeErr := io.Copy(file, contextReader{ctx, body})
	if writeErr == nil && n != size {
		writeErr = io.ErrUnexpectedEOF
	}
	syncErr := file.Sync()
	if err := errors.Join(writeErr, syncErr, file.Close()); err != nil {
		return err
	}
	if err := os.Rename(file.Name(), name); err != nil {
		return err
	}
	dir, err := os.Open(filepath.Dir(name))
	if err != nil {
		return err
	}
	return errors.Join(dir.Sync(), dir.Close())
}

func (l local) read(ctx context.Context, key string, limit int64) ([]byte, error) {
	file, err := l.open(ctx, key)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	return io.ReadAll(io.LimitReader(file, limit))
}

func (l local) open(ctx context.Context, key string) (io.ReadCloser, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return os.Open(l.name(key))
}

func (l local) openRange(ctx context.Context, key string, size, offset, length int64) (io.ReadCloser, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	file, err := os.Open(l.name(key))
	if err != nil {
		return nil, err
	}
	info, err := file.Stat()
	if err != nil || info.Size() != size {
		if err == nil {
			err = io.ErrUnexpectedEOF
		}
		return nil, errors.Join(err, file.Close())
	}
	return struct {
		io.Reader
		io.Closer
	}{contextReader{ctx, io.NewSectionReader(file, offset, length)}, file}, nil
}

func (l local) remove(ctx context.Context, key string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	err := os.Remove(l.name(key))
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	return err
}

func openBackend(cfg config.Env) (backend, error) {
	switch cfg.BlobBackend {
	case "localfs":
		return local{root: filepath.Join(cfg.DataRoot, "blobs")}, nil
	case "s3fs":
		return openS3Backend(cfg)
	default:
		return nil, fmt.Errorf("unknown Blob backend %q", cfg.BlobBackend)
	}
}
