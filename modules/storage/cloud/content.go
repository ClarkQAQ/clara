package blob

import (
	"bufio"
	"bytes"
	"context"
	"crypto/md5"
	"crypto/sha256"
	"crypto/sha512"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"hash"
	"hash/crc32"
	"io"
	"io/fs"
	"math"
	"os"
	"unicode/utf8"

	ent "clara/ent/cloud"
)

type contextReader struct {
	ctx context.Context
	io.Reader
}

func (r contextReader) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.Reader.Read(p)
}

type contentMeta struct {
	kind                string
	Size                int64
	SHA256, SHA512, md5 string
	crc                 uint32
}

type StagedContent struct {
	contentMeta
	path string
}

func (s *StagedContent) Open() (*os.File, error) { return os.Open(s.path) }
func (s *StagedContent) Close() error            { return os.Remove(s.path) }

func StageContent(ctx context.Context, reader io.Reader, limit int64) (*StagedContent, error) {
	return stageContent(ctx, reader, limit, nil)
}

// StageContent spools an upload before WriteScoped and checks its detected
// file type against the active store limits. The caller must close the result.
func (s *ScopedStore) StageContent(ctx context.Context, reader io.Reader) (*StagedContent, error) {
	staged, err := stageContent(ctx, reader, s.MaxUploadBytes(), s.storage)
	if err != nil {
		return nil, err
	}
	if err := s.checkSize(staged.kind, staged.Size); err != nil {
		return nil, errors.Join(err, staged.Close())
	}
	return staged, nil
}

func stageContent(ctx context.Context, reader io.Reader, limit int64, store *storage) (*StagedContent, error) {
	file, err := os.CreateTemp("", "clara-transfer-*")
	if err != nil {
		return nil, err
	}
	meta, err := scanContent(ctx, reader, limit, file)
	if errors.Is(err, ErrTreeLimit) && store != nil {
		if meta.kind == "zip" {
			// A truncated ZIP has no directory to distinguish Office from other archives.
			err = &FileSizeError{Kind: "file", Limit: limit}
		} else if sizeErr := store.checkSize(meta.kind, meta.Size); sizeErr != nil {
			err = sizeErr
		}
	}
	if err == nil && meta.kind == "zip" {
		meta.kind = officeKind(file, meta.Size)
	}
	if err := errors.Join(err, file.Close()); err != nil {
		_ = os.Remove(file.Name())
		return nil, err
	}
	return &StagedContent{contentMeta: meta, path: file.Name()}, nil
}

// Sniff the first 512 bytes while copying. io.ReadFull would hide a failure
// delivered with the last byte or turn a short clean EOF into ErrUnexpectedEOF.
type contentPrefix struct {
	data [512]byte
	n    int
}

func (p *contentPrefix) Write(data []byte) (int, error) {
	p.n += copy(p.data[p.n:], data)
	return len(data), nil
}

func scanContent(ctx context.Context, reader io.Reader, limit int64, dst io.Writer) (contentMeta, error) {
	if limit < 0 {
		return contentMeta{}, ErrTreeLimit
	}
	sha256Hash, sha512Hash, crc := sha256.New(), sha512.New(), crc32.NewIEEE()
	if limit < math.MaxInt64 {
		reader = io.LimitReader(reader, limit+1)
	}
	var prefix contentPrefix
	writers := []io.Writer{&prefix, sha256Hash, sha512Hash, crc, dst}
	md5Hash := md5.New()
	_, md5Err := md5Hash.Write(nil)
	if md5Err == nil {
		writers = append(writers, md5Hash)
	}
	size, err := io.Copy(io.MultiWriter(writers...), contextReader{ctx, reader})
	if err != nil {
		return contentMeta{}, err
	}
	meta := contentMeta{Size: size, kind: prefixKind(prefix.data[:prefix.n])}
	if size > limit {
		return meta, ErrTreeLimit
	}
	meta.SHA256 = hex.EncodeToString(sha256Hash.Sum(nil))
	meta.SHA512 = hex.EncodeToString(sha512Hash.Sum(nil))
	meta.crc = crc.Sum32()
	if md5Err == nil {
		meta.md5 = base64.StdEncoding.EncodeToString(md5Hash.Sum(nil))
	}
	return meta, nil
}

type contentSource struct {
	contentMeta
	open      func() (io.ReadSeekCloser, error)
	stage     *uploadBody
	header    string
	imageMeta []byte
}

func (s *StagedContent) source() contentSource {
	return contentSource{contentMeta: s.contentMeta, open: func() (io.ReadSeekCloser, error) { return s.Open() }}
}

type bytesContent struct{ *bytes.Reader }

func (bytesContent) Close() error { return nil }

func sourceFromBytes(ctx context.Context, body []byte) (contentSource, error) {
	meta, err := scanContent(ctx, bytes.NewReader(body), int64(len(body)), io.Discard)
	if meta.kind == "zip" {
		meta.kind = officeKind(bytes.NewReader(body), int64(len(body)))
	}
	return contentSource{contentMeta: meta, open: func() (io.ReadSeekCloser, error) {
		return bytesContent{bytes.NewReader(body)}, nil
	}}, err
}

func validateText(ctx context.Context, source contentSource) error {
	reader, err := source.open()
	if err != nil {
		return err
	}
	defer reader.Close()
	text := bufio.NewReader(contextReader{ctx, reader})
	for {
		char, width, err := text.ReadRune()
		switch {
		case errors.Is(err, io.EOF):
			return nil
		case err != nil:
			return err
		case char == 0 || (char == utf8.RuneError && width == 1):
			return fs.ErrInvalid
		}
	}
}

func (s *storage) putBlobSource(ctx context.Context, tx *ent.Tx, source contentSource, now int64, uploads *[]string) (string, error) {
	key := source.SHA512
	existing, err := s.scanStoredContent(ctx, key, source.Size, source.crc)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		*uploads = append(*uploads, key)
		if source.stage != nil {
			store := s.backend.(objectStore)
			err = store.copyObject(ctx, store.objectKey(key), source.stage.key, source.stage.etag, "application/octet-stream")
		} else {
			var reader io.ReadSeekCloser
			reader, err = source.open()
			if err == nil {
				err = errors.Join(s.backend.putStream(ctx, key, reader, source.Size, source.SHA256, source.md5), reader.Close())
			}
		}
		if err != nil {
			return "", err
		}
		if source.stage == nil {
			if _, err := s.scanStoredContent(ctx, key, source.Size, source.crc); err != nil {
				return "", err
			}
		}
	case err != nil:
		return "", err
	case existing.SHA512 != source.SHA512:
		return "", fmt.Errorf("blob content differs from its digest")
	}
	if existing.SHA512 == "" && source.kind == "image" && source.imageMeta == nil {
		// Knowledge writes can originate inside an existing transaction.
		source.imageMeta = s.readImageInfo(ctx, source)
	}
	return key, source.saveBlob(ctx, tx, now)
}

func (source contentSource) saveBlob(ctx context.Context, tx *ent.Tx, now int64) error {
	create := tx.Blob.Create()
	if len(source.imageMeta) > 0 {
		create.SetImageMeta(source.imageMeta)
	}
	return create.SetID(source.SHA512).SetChecksum(int64(source.crc)).SetSize(source.Size).SetCreatedAt(now).SetTouchedAt(now).
		OnConflictColumns("digest").UpdateTouchedAt().Exec(ctx)
}

func (s *storage) scanStoredContent(ctx context.Context, key string, size int64, checksum uint32) (contentMeta, error) {
	reader, err := s.backend.open(ctx, key)
	if err != nil {
		return contentMeta{}, err
	}
	defer reader.Close()
	meta, err := scanContent(ctx, reader, size, io.Discard)
	if err != nil {
		return contentMeta{}, err
	}
	if meta.Size != size || meta.crc != checksum || meta.SHA512 != key {
		return contentMeta{}, fmt.Errorf("blob integrity check failed")
	}
	return meta, nil
}

func contentDigest(key string) (hash.Hash, error) {
	for _, char := range key {
		if char >= '0' && char <= '9' || char >= 'a' && char <= 'f' {
			continue
		}
		return nil, fmt.Errorf("invalid blob digest")
	}
	switch len(key) {
	case sha512.Size * 2:
		return sha512.New(), nil
	default:
		return nil, fmt.Errorf("invalid blob digest")
	}
}
