package agentfs

import (
	"bytes"
	"context"
	"errors"
	"io"
	"io/fs"

	"clara/internal/selected/storage/cloud"
)

// Text continuations use the same revision as the header read.
type storedReader struct {
	io.ReadCloser
	ctx     context.Context
	store   *blob.Store
	content blob.DownloadContent
	offset  int64
}

func (r *storedReader) Read(p []byte) (int, error) {
	n, err := r.ReadCloser.Read(p)
	r.offset += int64(n)
	return n, err
}

func (r *storedReader) Seek(offset int64, whence int) (int64, error) {
	switch whence {
	case io.SeekStart:
	case io.SeekCurrent:
		offset += r.offset
	case io.SeekEnd:
		offset += r.content.Size
	default:
		return 0, fs.ErrInvalid
	}
	if offset < 0 {
		return 0, fs.ErrInvalid
	}
	if offset == r.offset {
		return offset, nil
	}
	if offset > r.content.Size {
		return 0, io.EOF
	}
	var reader io.ReadCloser
	var err error
	switch offset {
	case r.content.Size:
		reader = io.NopCloser(bytes.NewReader(nil))
	case 0:
		reader, err = r.store.OpenScanFile(r.ctx, r.content)
	default:
		reader, err = r.store.OpenDownloadRange(r.ctx, r.content, offset, r.content.Size-offset)
	}
	if err != nil {
		return 0, err
	}
	if err := r.Close(); err != nil {
		return 0, errors.Join(err, reader.Close())
	}
	r.ReadCloser, r.offset = reader, offset
	return offset, nil
}
