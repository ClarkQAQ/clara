package blob

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"path"
	"slices"

	cachepolicy "clara/internal/cache"
	"clara/pkg/util/cache"
)

type cachedBlob struct {
	body     []byte
	size     int64
	checksum uint32
}

func newContentCache() *cache.Cache[string, cachedBlob] {
	return cache.NewWeighted(cachepolicy.Blob, func(_ string, value cachedBlob) uint32 {
		return uint32(max(cap(value.body), cachepolicy.BlobMinWeight))
	})
}

func cacheableBlobSize(size int64) bool {
	return size >= 0 && size <= cachepolicy.BlobObjectMaxBytes
}

func (s *storage) readFileBlob(ctx context.Context, name, key string, size int64, checksum uint32) ([]byte, error) {
	var body []byte
	var err error
	switch path.Base(name) {
	case "AGENTS.md", "AGENTS.override.md":
		// Rule evaluation must detect missing or damaged backing objects.
		body, err = s.readVerifiedUncached(ctx, key, size, checksum)
	default:
		body, err = s.readVerified(ctx, key, size, checksum)
	}
	return fileContentResult(name, body, err)
}

func fileContentResult(name string, body []byte, err error) ([]byte, error) {
	if errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("stored content missing for %q", name)
	}
	return body, err
}

func (s *storage) readVerified(ctx context.Context, key string, size int64, checksum uint32) ([]byte, error) {
	if !cacheableBlobSize(size) {
		return s.readVerifiedUncached(ctx, key, size, checksum)
	}
	content, err := s.contents.Get(ctx, key, func(ctx context.Context, key string) (cachedBlob, error) {
		body, err := s.readVerifiedUncached(ctx, key, size, checksum)
		return cachedBlob{body: body, size: size, checksum: checksum}, err
	})
	if (content.size != size || content.checksum != checksum) && ctx.Err() == nil {
		return s.readVerifiedUncached(ctx, key, size, checksum)
	}
	return slices.Clone(content.body), err
}

func (s *storage) readVerifiedUncached(ctx context.Context, key string, size int64, checksum uint32) ([]byte, error) {
	return readBlobBody(s.openVerified(ctx, key, size, checksum))
}

func readBlobBody(reader io.ReadCloser, err error) ([]byte, error) {
	if err != nil {
		return nil, err
	}
	defer reader.Close()
	return io.ReadAll(reader)
}

func (s *storage) removeBlob(ctx context.Context, key string) error {
	err := s.backend.remove(ctx, key)
	s.contents.Invalidate(key)
	return err
}
