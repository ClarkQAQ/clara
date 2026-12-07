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

	"clara/internal/blob"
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
}

// ReadFileSource resolves the file through the workspace and bounds the read.
func (f Files) ReadFileSource(ctx context.Context, value string, maxBytes int64) (FileSource, error) {
	return f.fileSource(ctx, value, maxBytes, "")
}

// ValidateFileSource checks current access to the exact version without relying on cached bytes.
func (f Files) ValidateFileSource(ctx context.Context, source FileSource, maxBytes int64) error {
	if source.Canonical == "" || source.Revision == "" {
		return fs.ErrInvalid
	}
	_, err := f.fileSource(ctx, source.Canonical, maxBytes, source.Revision)
	return err
}

func (f Files) fileSource(ctx context.Context, value string, maxBytes int64, expected string) (FileSource, error) {
	maxBytes = min(maxBytes, f.Store.MaxFileBytes())
	if value == "" || maxBytes <= 0 || maxBytes == math.MaxInt64 {
		return FileSource{}, fs.ErrInvalid
	}
	return access(ctx, f, corefs.Path(value), func(name string) (FileSource, error) {
		return f.namespace().localFileSource(ctx, name, maxBytes, expected)
	}, func(files corefs.FS, target Target) (FileSource, error) {
		return readRemoteFileSource(ctx, files, target, maxBytes, expected)
	})
}

func (n Namespace) localFileSource(ctx context.Context, name string, maxBytes int64, expected string) (FileSource, error) {
	entry, err := n.lookup(name)
	if err != nil {
		return FileSource{}, err
	}
	if entry.synthetic || entry.virtual == SpaceRoot {
		return FileSource{}, fs.ErrInvalid
	}
	var content blob.DownloadContent
	switch {
	case entry.scope == blob.ConversationFiles:
		content, err = n.ConversationFile(ctx, entry.virtual)
	case entry.wiki:
		content, err = n.Wiki.StorageDownloadMetadata(ctx, n.Account, entry.physical)
	case entry.skill:
		content, err = n.Store.SharedSkillDownloadMetadata(ctx, n.Account, entry.share, entry.physical)
	case entry.share != "":
		content, err = n.Store.SharedDownloadMetadata(ctx, n.Account, entry.share, entry.physical)
	default:
		content, err = n.storage(entry).DownloadMetadata(ctx, n.Account, entry.physical)
	}
	if err != nil {
		return FileSource{}, err
	}
	source := FileSource{
		Canonical: (Target{Scheme: "local", Path: entry.virtual}).String(), Name: path.Base(entry.virtual),
		Revision: content.Revision, Sensitive: entry.sensitive(),
	}
	if entry.wiki {
		if title, ok := content.Meta["title"].(string); ok && title != "" {
			source.Name = title
		}
	}
	if content.Size > maxBytes {
		return FileSource{}, fileSourceSizeError(maxBytes)
	}
	if expected != "" {
		if content.Revision != expected {
			return FileSource{}, blob.ErrVersionConflict
		}
		return source, nil
	}
	source.Data, err = n.Store.ReadDownload(ctx, content)
	return source, err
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
	data, err := io.ReadAll(io.LimitReader(reader, maxBytes+1))
	if err := errors.Join(err, reader.Close()); err != nil {
		return FileSource{}, err
	}
	if int64(len(data)) > maxBytes {
		return FileSource{}, fileSourceSizeError(maxBytes)
	}
	digest := sha256.Sum256(data)
	source := FileSource{Canonical: target.String(), Name: path.Base(target.Path), Revision: hex.EncodeToString(digest[:])}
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
