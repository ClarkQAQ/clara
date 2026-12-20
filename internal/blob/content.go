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

	"clara/internal/db/ent"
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

func stageContent(ctx context.Context, reader io.Reader, limit int64, store *storage) (*StagedContent, error) {
	file, err := os.CreateTemp("", "clara-transfer-*")
	if err != nil {
		return nil, err
	}
	meta, err := scanContent(ctx, reader, limit, file)
	if errors.Is(err, ErrTreeLimit) && store != nil && meta.kind != "zip" {
		if sizeErr := store.checkSize(meta.kind, meta.Size); sizeErr != nil {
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

func scanContent(ctx context.Context, reader io.Reader, limit int64, dst io.Writer) (contentMeta, error) {
	if limit < 0 {
		return contentMeta{}, ErrTreeLimit
	}
	sha256Hash, sha512Hash, crc := sha256.New(), sha512.New(), crc32.NewIEEE()
	if limit < math.MaxInt64 {
		reader = io.LimitReader(reader, limit+1)
	}
	var prefix [512]byte
	n, err := io.ReadFull(contextReader{ctx, reader}, prefix[:])
	if err != nil && err != io.EOF && err != io.ErrUnexpectedEOF {
		return contentMeta{}, err
	}
	reader = io.MultiReader(bytes.NewReader(prefix[:n]), reader)
	writers := []io.Writer{sha256Hash, sha512Hash, crc, dst}
	md5Hash := md5.New()
	_, md5Err := md5Hash.Write(nil)
	if md5Err == nil {
		writers = append(writers, md5Hash)
	}
	size, err := io.Copy(io.MultiWriter(writers...), contextReader{ctx, reader})
	if err != nil {
		return contentMeta{}, err
	}
	if size > limit {
		return contentMeta{Size: size, kind: prefixKind(prefix[:n])}, ErrTreeLimit
	}
	meta := contentMeta{kind: prefixKind(prefix[:n]),
		Size: size, SHA256: hex.EncodeToString(sha256Hash.Sum(nil)),
		SHA512: hex.EncodeToString(sha512Hash.Sum(nil)), crc: crc.Sum32(),
	}
	if md5Err == nil {
		meta.md5 = base64.StdEncoding.EncodeToString(md5Hash.Sum(nil))
	}
	return meta, nil
}

type contentSource struct {
	contentMeta
	open   func() (io.ReadSeekCloser, error)
	stage  *uploadBody
	header string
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
	if errors.Is(err, fs.ErrNotExist) {
		legacy, lookupErr := tx.Blob.Get(ctx, source.SHA256)
		if lookupErr != nil && !ent.IsNotFound(lookupErr) {
			return "", lookupErr
		}
		if legacy != nil && legacy.Size == source.Size && uint32(legacy.Checksum) == source.crc {
			old, oldErr := s.scanStoredContent(ctx, source.SHA256, source.Size, source.crc)
			if oldErr != nil && !errors.Is(oldErr, fs.ErrNotExist) {
				return "", oldErr
			}
			if oldErr == nil && old.SHA512 == source.SHA512 {
				key, existing, err = source.SHA256, old, nil
			}
		}
	}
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
	err = tx.Blob.Create().SetID(key).SetChecksum(int64(source.crc)).SetSize(source.Size).SetCreatedAt(now).SetTouchedAt(now).
		OnConflictColumns("digest").UpdateTouchedAt().Exec(ctx)
	return key, err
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
	if meta.Size != size || meta.crc != checksum || (meta.SHA256 != key && meta.SHA512 != key) {
		return contentMeta{}, fmt.Errorf("blob integrity check failed")
	}
	return meta, nil
}

func contentDigest(key string) (hash.Hash, error) {
	for _, char := range key {
		if !(char >= '0' && char <= '9' || char >= 'a' && char <= 'f') {
			return nil, fmt.Errorf("invalid blob digest")
		}
	}
	switch len(key) {
	case sha256.Size * 2:
		return sha256.New(), nil
	case sha512.Size * 2:
		return sha512.New(), nil
	default:
		return nil, fmt.Errorf("invalid blob digest")
	}
}
