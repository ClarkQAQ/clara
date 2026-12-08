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
	"time"

	"clara/internal/db/ent"
)

type DownloadContent struct {
	Entry
	Revision string
	checksum uint32
	empty    bool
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
		entry, err := s.findFile(ctx, tx.Client(), account, name)
		if err == fs.ErrNotExist && s.kind.virtualTextFile() {
			content = DownloadContent{Entry: Entry{Path: name, Mode: 0600}, Revision: emptyDigest, empty: true}
			return nil
		}
		if err != nil {
			return err
		}
		if entry.digest == nil {
			return fs.ErrNotExist
		}
		content = DownloadContent{Entry: entry.Entry, Revision: *entry.digest, checksum: entry.checksum}
		return nil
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

func (s *ScopedStore) VisitTreeContent(ctx context.Context, account string, roots []string, visit func(string, Entry, io.Reader) error) error {
	return s.VisitTreeContentVersion(ctx, account, roots, "", visit)
}

func (s *ScopedStore) VisitTreeContentVersion(ctx context.Context, account string, roots []string, expected string, visit func(string, Entry, io.Reader) error) error {
	roots, err := s.treeRoots(roots)
	if err != nil {
		return err
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	snapshot, err := s.treeSnapshot(ctx, account, roots)
	if err != nil {
		return err
	}
	return s.visitTreeSnapshot(ctx, roots, expected, snapshot, visit)
}

func (s *ScopedStore) visitTreeSnapshot(ctx context.Context, roots []string, expected string, snapshot map[string][]treeEntry, visit func(string, Entry, io.Reader) error) error {
	if expected != "" {
		versions := make(map[string]string, len(snapshot))
		for root, entries := range snapshot {
			versions[root] = versionFor(entries)
		}
		if TreeContentRevision(versions) != expected {
			return ErrVersionConflict
		}
	}
	for _, root := range roots {
		for _, item := range snapshot[root] {
			if err := ctx.Err(); err != nil {
				return err
			}
			entry := Entry{Path: item.Path, Mode: item.Mode, Size: item.size, Modified: time.UnixMilli(item.modified)}
			if item.digest == nil {
				if err := visit(root, entry, nil); err != nil {
					return err
				}
				continue
			}
			body, err := s.openVerified(ctx, *item.digest, item.size, item.checksum)
			if err != nil {
				return err
			}
			if err := errors.Join(visit(root, entry, body), body.Close()); err != nil {
				return err
			}
		}
	}
	return nil
}
