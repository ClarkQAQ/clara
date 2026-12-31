package blob

import (
	"cmp"
	"context"
	"errors"
	"io"
)

// Most copies only need the stored size. Read each ambiguous object once,
// regardless of how many paths in the tree refer to the same bytes.
func (s *storage) checkCopyLimits(ctx context.Context, entries []fileEntry) error {
	settings := s.values()
	limits := settings.Limits()
	base := settings.Storage.MaxFileBytes
	minimum := min(base, limits.PDFBytes, limits.ImageBytes, limits.OfficeBytes, limits.TextBytes, limits.AudioBytes, limits.VideoBytes)
	maximum := max(base, limits.PDFBytes, limits.ImageBytes, limits.OfficeBytes, limits.TextBytes, limits.AudioBytes, limits.VideoBytes)
	checked := make(map[string]bool)
	for _, entry := range entries {
		if entry.digest == nil || entry.Size <= minimum || checked[*entry.digest] {
			continue
		}
		if minimum == maximum {
			return &FileSizeError{Kind: "file", Limit: base}
		}
		// This transaction holds the upload lock. Avoid taking the cache lock
		// in reverse order from object collection.
		r := &copyReaderAt{ctx: ctx, backend: s.backend, key: *entry.digest, size: entry.Size}
		var prefix [512]byte
		n, err := r.ReadAt(prefix[:min(int64(len(prefix)), entry.Size)], 0)
		if err != nil {
			return err
		}
		kind := prefixKind(prefix[:n])
		if kind == "zip" {
			kind = ""
			if limits.OfficeBytes != base {
				kind = officeKind(r, entry.Size)
				if r.failure != nil {
					return r.failure
				}
			}
		}
		limit := cmp.Or(limits.FileLimit(kind), base)
		if entry.Size > limit {
			return &FileSizeError{Kind: cmp.Or(kind, "file"), Limit: limit}
		}
		checked[*entry.digest] = true
	}
	return ctx.Err()
}

type copyReaderAt struct {
	ctx     context.Context
	backend backend
	key     string
	size    int64
	failure error
}

func (r *copyReaderAt) ReadAt(p []byte, offset int64) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	if offset < 0 || offset >= r.size {
		return 0, io.EOF
	}
	length := min(int64(len(p)), r.size-offset)
	reader, err := r.backend.openRange(r.ctx, r.key, r.size, offset, length)
	if err != nil {
		r.failure = err
		return 0, err
	}
	n, err := io.ReadFull(reader, p[:length])
	if err = errors.Join(err, reader.Close()); err != nil {
		r.failure = err
		return n, err
	}
	if n < len(p) {
		return n, io.EOF
	}
	return n, nil
}
