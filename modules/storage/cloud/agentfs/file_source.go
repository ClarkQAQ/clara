package agentfs

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math"
	"path"

	"clara/internal/selected/storage/cloud"
	corefs "clara/pkg/tool/fs"
)

var ErrFileSourceTooLarge = errors.New("file exceeds the source size limit")

// FileSource identifies the authorized version of a file read for inspection.
type FileSource struct {
	Canonical string
	Name      string
	Revision  string
	Data      []byte
	Sensitive bool
	Size      int64
	Kind      string
}

// ReadFileSource resolves the file through the workspace and bounds the read.
func (f Files) ReadFileSource(ctx context.Context, value string, maxBytes int64) (FileSource, error) {
	return f.fileSource(ctx, value, maxBytes, FileSource{})
}

// ValidateFileSource checks current access to the exact version without relying on cached bytes.
func (f Files) ValidateFileSource(ctx context.Context, source FileSource, maxBytes int64) error {
	if source.Canonical == "" || source.Revision == "" {
		return fs.ErrInvalid
	}
	_, err := f.fileSource(ctx, source.Canonical, maxBytes, source)
	return err
}

func (f Files) fileSource(ctx context.Context, value string, maxBytes int64, expected FileSource) (FileSource, error) {
	if maxBytes <= 0 {
		maxBytes = f.Store.MaxUploadBytes()
	} else {
		maxBytes = min(maxBytes, f.Store.MaxUploadBytes())
	}
	if value == "" || maxBytes <= 0 {
		return FileSource{}, fs.ErrInvalid
	}
	return access(ctx, f, corefs.Path(value), func(name string) (FileSource, error) {
		return f.namespace().localFileSource(ctx, name, maxBytes, expected)
	}, func(files corefs.FS, target Target) (FileSource, error) {
		source, err := readRemoteFileSource(ctx, files, target, maxBytes, expected.Revision)
		if err == nil && source.Size > f.Store.FileLimit(source.Kind) {
			return FileSource{}, fileSourceSizeError(f.Store.FileLimit(source.Kind))
		}
		return source, err
	})
}

// DownloadMetadata resolves an authorized revision without loading the file body.
func (n Namespace) DownloadMetadata(ctx context.Context, name string) (blob.DownloadContent, error) {
	_, content, err := n.download(ctx, name)
	return content, err
}

func (n Namespace) download(ctx context.Context, name string) (mountEntry, blob.DownloadContent, error) {
	entry, err := n.lookup(name)
	if err != nil {
		return mountEntry{}, blob.DownloadContent{}, err
	}
	if entry.synthetic || entry.virtual == MountRoot {
		return mountEntry{}, blob.DownloadContent{}, fs.ErrInvalid
	}
	var content blob.DownloadContent
	switch {
	case entry.attachment:
		content, err = n.ConversationFile(ctx, entry.virtual)
	case entry.share != "":
		content, err = n.Store.SharedDownloadMetadata(ctx, n.Account, entry.share, entry.physical)
	default:
		content, err = n.storage(entry).DownloadMetadata(ctx, n.Account, entry.physical)
	}
	return entry, content, err
}

func (n Namespace) localFileSource(ctx context.Context, name string, maxBytes int64, expected FileSource) (FileSource, error) {
	entry, content, err := n.download(ctx, name)
	if err != nil {
		return FileSource{}, err
	}
	source := FileSource{
		Canonical: (Target{Scheme: "local", Path: entry.virtual}).String(), Name: path.Base(entry.virtual),
		Revision: content.Revision, Sensitive: entry.sensitive() || content.Sensitive,
	}
	if content.Size > maxBytes {
		return FileSource{}, fileSourceSizeError(maxBytes)
	}
	if expected.Revision != "" && content.Revision != expected.Revision {
		return FileSource{}, blob.ErrVersionConflict
	}
	if expected.Revision != "" && (expected.Kind != "" || !n.Store.HasFileOverrides()) {
		if limit := n.Store.FileLimit(expected.Kind); content.Size > limit {
			return FileSource{}, fileSourceSizeError(limit)
		}
		return source, nil
	}
	data, err := n.Store.ReadDownload(ctx, content)
	if err != nil {
		return FileSource{}, err
	}
	source.Kind, source.Size = blob.FileKind(data), content.Size
	if limit := n.Store.FileLimit(source.Kind); content.Size > limit {
		return FileSource{}, fileSourceSizeError(limit)
	}
	if expected.Revision == "" {
		source.Data = data
	}
	return source, nil
}

func readRemoteFileSource(ctx context.Context, files corefs.FS, target Target, maxBytes int64, expected string) (FileSource, error) {
	name := corefs.Path(target.Path)
	entry, err := files.Stat(ctx, name)
	if err != nil {
		return FileSource{}, err
	}
	if !entry.Mode.IsRegular() {
		return FileSource{}, fs.ErrInvalid
	}
	if entry.Size > maxBytes {
		return FileSource{}, fileSourceSizeError(maxBytes)
	}
	reader, err := files.Open(ctx, name)
	if err != nil {
		return FileSource{}, err
	}
	data, err := io.ReadAll(io.LimitReader(reader, min(math.MaxInt64-1, maxBytes)+1))
	if err := errors.Join(err, reader.Close()); err != nil {
		return FileSource{}, err
	}
	if int64(len(data)) > maxBytes {
		return FileSource{}, fileSourceSizeError(maxBytes)
	}
	digest := sha256.Sum256(data)
	source := FileSource{Kind: blob.FileKind(data), Size: int64(len(data)), Canonical: target.String(), Name: path.Base(target.Path), Revision: hex.EncodeToString(digest[:])}
	if expected != "" {
		if source.Revision != expected {
			return FileSource{}, blob.ErrVersionConflict
		}
		return source, nil
	}
	source.Data = data
	return source, nil
}

func fileSourceSizeError(maxBytes int64) error {
	return fmt.Errorf("%w (%d bytes)", ErrFileSourceTooLarge, maxBytes)
}
