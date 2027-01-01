package blob

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"hash"
	"hash/crc32"
	"io"
	"io/fs"
	"strings"

	ent "clara/ent/cloud"
)

type DownloadContent struct {
	Entry
	ImagePreview
	Revision  string
	Sensitive bool
	checksum  uint32
	empty     bool
}

func (e fileEntry) downloadContent() DownloadContent {
	return DownloadContent{Entry: e.Entry, Revision: *e.digest, checksum: e.checksum, ImagePreview: imagePreview(e.imageMeta)}
}

func EmptyDocument(name string) DownloadContent {
	return DownloadContent{Entry: Entry{Path: name, Mode: 0600}, Revision: emptyDigest, empty: true}
}

// DownloadContent resolves the exact canonical path using the caller's
// authorization transaction. Open the immutable revision after the transaction.
func (s *ScopedStore) DownloadContent(ctx context.Context, client *ent.Client, owner, name string) (DownloadContent, error) {
	clean, err := s.clean(name)
	if err != nil {
		return DownloadContent{}, err
	}
	if clean != name || clean == "/" {
		return DownloadContent{}, fs.ErrInvalid
	}
	return s.findDownload(ctx, client, owner, name)
}

func (s *ScopedStore) findDownload(ctx context.Context, client *ent.Client, owner, name string) (DownloadContent, error) {
	entry, err := s.findFile(ctx, client, owner, name)
	if err != nil {
		return DownloadContent{}, err
	}
	if entry.digest == nil {
		return DownloadContent{}, fs.ErrNotExist
	}
	return entry.downloadContent(), nil
}

func (s *ScopedStore) DownloadMetadata(ctx context.Context, account, name string) (DownloadContent, error) {
	name, err := s.clean(name)
	if err != nil {
		return DownloadContent{}, err
	}
	if name == "/" {
		return DownloadContent{}, fs.ErrNotExist
	}
	var content DownloadContent
	err = s.db.Read(ctx, func(tx *ent.Tx) error {
		content, err = s.findDownload(ctx, tx.Client(), account, name)
		if isFileLookupMiss(err) && s.kind.virtualTextFile() {
			content = EmptyDocument(name)
			return nil
		}
		return err
	})
	return content, err
}

func (s *Store) OpenDownload(ctx context.Context, content DownloadContent) (io.ReadCloser, error) {
	if content.empty {
		return io.NopCloser(strings.NewReader("")), nil
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.openVerified(ctx, content.Revision, content.Size, content.checksum)
}

// ReadDownload buffers previously resolved content and reuses verified small objects.
func (s *Store) ReadDownload(ctx context.Context, content DownloadContent) ([]byte, error) {
	if content.empty || !cacheableBlobSize(content.Size) {
		return readBlobBody(s.OpenDownload(ctx, content))
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.readVerified(ctx, content.Revision, content.Size, content.checksum)
}

func (s *Store) OpenDownloadRange(ctx context.Context, content DownloadContent, offset, length int64) (io.ReadCloser, error) {
	if _, err := contentDigest(content.Revision); err != nil || offset < 0 || length <= 0 || length > content.Size || offset > content.Size-length {
		return nil, errors.New("invalid stored blob range")
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.backend.openRange(ctx, content.Revision, content.Size, offset, length)
}

func (s *storage) openVerified(ctx context.Context, key string, size int64, checksum uint32) (io.ReadCloser, error) {
	digest, err := contentDigest(key)
	if err != nil || size < 0 {
		return nil, fmt.Errorf("invalid stored blob metadata")
	}
	reader, err := s.backend.open(ctx, key)
	if err != nil {
		return nil, err
	}
	return &verifiedRead{ReadCloser: reader, ctx: ctx, hash: digest, crc: crc32.NewIEEE(),
		remaining: size, key: key, checksum: checksum}, nil
}

type verifiedRead struct {
	io.ReadCloser
	ctx       context.Context
	hash      hash.Hash
	crc       hash.Hash32
	remaining int64
	key       string
	checksum  uint32
	done      bool
}

func (r *verifiedRead) Read(p []byte) (int, error) {
	if r.done {
		return 0, io.EOF
	}
	if len(p) == 0 {
		return 0, nil
	}
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	var n int
	var err error
	if r.remaining > 0 {
		n, err = r.ReadCloser.Read(p[:min(int64(len(p)), r.remaining)])
		_, _ = r.hash.Write(p[:n])
		_, _ = r.crc.Write(p[:n])
		r.remaining -= int64(n)
	}
	if err != nil && !errors.Is(err, io.EOF) {
		return n, err
	}
	if r.remaining > 0 {
		if errors.Is(err, io.EOF) {
			return n, io.ErrUnexpectedEOF
		}
		return n, nil
	}
	if err == nil {
		var extra [1]byte
		_, err = io.ReadFull(r.ReadCloser, extra[:])
		if err == nil {
			return 0, fmt.Errorf("blob exceeds stored size")
		}
		if !errors.Is(err, io.EOF) {
			return 0, err
		}
	}
	r.done = true
	if hex.EncodeToString(r.hash.Sum(nil)) != r.key || r.crc.Sum32() != r.checksum {
		return 0, fmt.Errorf("blob integrity check failed")
	}
	return n, io.EOF
}
