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

	"clara-cloud/internal/blob"
	corefs "clara-code/pkg/tool/fs"
)

var ErrImageSourceTooLarge = errors.New("image exceeds the source size limit")

// ImageSource identifies the authorized version of a file read for image inspection.
type ImageSource struct {
	Canonical string
	Name      string
	Revision  string
	Data      []byte
	Sensitive bool
}

// ReadImageSource resolves the file through the workspace and bounds the read before decoding.
func (f Files) ReadImageSource(ctx context.Context, value string, maxBytes int64) (ImageSource, error) {
	return f.imageSource(ctx, value, maxBytes, "")
}

// ValidateImageSource checks current access to the exact version without relying on cached bytes.
func (f Files) ValidateImageSource(ctx context.Context, source ImageSource, maxBytes int64) error {
	if source.Canonical == "" || source.Revision == "" {
		return fs.ErrInvalid
	}
	_, err := f.imageSource(ctx, source.Canonical, maxBytes, source.Revision)
	return err
}

func (f Files) imageSource(ctx context.Context, value string, maxBytes int64, expected string) (ImageSource, error) {
	maxBytes = min(maxBytes, f.Store.MaxFileBytes())
	if value == "" || maxBytes <= 0 || maxBytes == math.MaxInt64 {
		return ImageSource{}, fs.ErrInvalid
	}
	return access(ctx, f, corefs.Path(value), func(name string) (ImageSource, error) {
		return f.namespace().localImageSource(ctx, name, maxBytes, expected)
	}, func(files corefs.FS, target Target) (ImageSource, error) {
		return readRemoteImageSource(ctx, files, target, maxBytes, expected)
	})
}

func (n Namespace) localImageSource(ctx context.Context, name string, maxBytes int64, expected string) (ImageSource, error) {
	entry, err := n.lookup(name)
	if err != nil {
		return ImageSource{}, err
	}
	if entry.synthetic || entry.virtual == SpaceRoot {
		return ImageSource{}, fs.ErrInvalid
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
		return ImageSource{}, err
	}
	source := ImageSource{
		Canonical: (Target{Scheme: "local", Path: entry.virtual}).String(), Name: path.Base(entry.virtual),
		Revision: content.Revision, Sensitive: entry.sensitive(),
	}
	if source.Sensitive {
		observeAccess(ctx, entry.virtual, content.ID)
	}
	if entry.wiki {
		if title, ok := content.Meta["title"].(string); ok && title != "" {
			source.Name = title
		}
	}
	if content.Size > maxBytes {
		return ImageSource{}, imageSourceSizeError(maxBytes)
	}
	if expected != "" {
		if content.Revision != expected {
			return ImageSource{}, blob.ErrVersionConflict
		}
		return source, nil
	}
	source.Data, err = n.Store.ReadDownload(ctx, content)
	return source, err
}

func readRemoteImageSource(ctx context.Context, files corefs.FS, target Target, maxBytes int64, expected string) (ImageSource, error) {
	name := corefs.Path(target.Path)
	entry, err := files.Stat(ctx, name)
	if err != nil {
		return ImageSource{}, err
	}
	if !entry.Mode.IsRegular() {
		return ImageSource{}, fs.ErrInvalid
	}
	if entry.Size > maxBytes {
		return ImageSource{}, imageSourceSizeError(maxBytes)
	}
	reader, err := files.Open(ctx, name)
	if err != nil {
		return ImageSource{}, err
	}
	data, err := io.ReadAll(io.LimitReader(reader, maxBytes+1))
	if err := errors.Join(err, reader.Close()); err != nil {
		return ImageSource{}, err
	}
	if int64(len(data)) > maxBytes {
		return ImageSource{}, imageSourceSizeError(maxBytes)
	}
	digest := sha256.Sum256(data)
	source := ImageSource{Canonical: target.String(), Name: path.Base(target.Path), Revision: hex.EncodeToString(digest[:])}
	if expected != "" {
		if source.Revision != expected {
			return ImageSource{}, blob.ErrVersionConflict
		}
		return source, nil
	}
	source.Data = data
	return source, nil
}

func imageSourceSizeError(maxBytes int64) error {
	return fmt.Errorf("%w (%d bytes)", ErrImageSourceTooLarge, maxBytes)
}
