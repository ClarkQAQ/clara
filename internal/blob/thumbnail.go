package blob

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"

	ent "clara/ent/cloud"
	"clara/ent/cloud/file"
	"clara/ent/cloud/trashfile"

	cachepolicy "clara/internal/cache"
	imagefile "clara/pkg/tool/fs/image"
	"clara/pkg/util/cache"
)

// One two-density rendition serves both the 250px tile and its folder stack.
const thumbnailEdge = 512

type thumbnailKey struct {
	digest string
	pixels int
}

type Thumbnail struct {
	Data []byte
	MIME string
}

func newThumbnailCache() *cache.Cache[thumbnailKey, Thumbnail] {
	return cache.NewWeighted(cachepolicy.Blob, func(_ thumbnailKey, v Thumbnail) uint32 {
		return uint32(max(cap(v.Data), cachepolicy.BlobMinWeight))
	})
}

func (s *Store) GridThumbnail(ctx context.Context, actor, id, trashID string) (Thumbnail, error) {
	var object *ent.Blob
	err := s.db.Read(ctx, func(tx *ent.Tx) error {
		if trashID != "" {
			f, err := tx.TrashFile.Query().Where(trashfile.ItemIDEQ(trashID), trashfile.PublicIDEQ(id), trashfile.MediaClassEQ("image"),
				trashfile.HasItemWith(availableTrash(actor))).WithBlob().Only(ctx)
			if err != nil {
				return fileError(err)
			}
			object = f.Edges.Blob
			return nil
		}
		access, err := s.libraryAccess(ctx, tx.Client(), actor)
		if err != nil {
			return err
		}
		f, err := access.base(tx.Client(), "", false).Where(file.PublicIDEQ(id), file.MediaClassEQ("image")).WithBlob().Only(ctx)
		if err != nil {
			return fileError(err)
		}
		object = f.Edges.Blob
		return nil
	})
	if err != nil {
		return Thumbnail{}, err
	}
	if object == nil {
		return Thumbnail{}, fs.ErrNotExist
	}
	limits := s.Limits()
	if object.Size > limits.ImageBytes {
		return Thumbnail{}, &FileSizeError{Kind: "image", Limit: limits.ImageBytes}
	}
	key := thumbnailKey{object.ID, limits.ImagePixels}
	load := func(ctx context.Context, _ thumbnailKey) (Thumbnail, error) {
		data, err := s.ReadDownload(ctx, DownloadContent{Entry: Entry{Size: object.Size}, Revision: object.ID, checksum: uint32(object.Checksum)})
		if err != nil {
			return Thumbnail{}, err
		}
		if err := ctx.Err(); err != nil {
			return Thumbnail{}, err
		}
		var img imageInfo
		_ = json.Unmarshal(object.ImageMeta, &img)
		view, err := imagefile.Normalize(data, "", imagefile.Options{
			MaxBytes: limits.ImageBytes, MaxPixels: int64(limits.ImagePixels),
			MaxDimension: thumbnailEdge, FirstFrame: true, Orientation: img.orientation(),
		})
		if err != nil {
			return Thumbnail{}, fs.ErrInvalid
		}
		return Thumbnail{view.Data, view.MIME}, nil
	}
	// A canceled request may have started the load for another visible copy.
	thumb, err := s.thumbnails.Get(ctx, key, load)
	if ctx.Err() == nil && (errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded)) {
		return s.thumbnails.Get(ctx, key, load)
	}
	return thumb, err
}
