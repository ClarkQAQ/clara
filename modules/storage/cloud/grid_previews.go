package blob

import (
	"context"
	"path"
	"slices"
	"time"

	ent "clara/ent/cloud"
	storedblob "clara/ent/cloud/blob"
	"clara/ent/cloud/file"
	"clara/ent/cloud/predicate"
	"clara/ent/cloud/trashfile"
	"clara/ent/cloud/trashitem"
	"entgo.io/ent/dialect/sql"
)

// The stack occupies three layers regardless of the directory's size.
const coverLayers = 3

type GridPreview struct {
	ImagePreview
	ID            string        `json:"id"`
	Name          string        `json:"name"`
	Kind          string        `json:"kind"`
	Title         string        `json:"title,omitempty"`
	Description   string        `json:"description,omitempty"`
	ImageRevision string        `json:"imageRevision,omitempty"`
	Cover         []GridPreview `json:"cover,omitempty"`
}

func previewBlob(q *ent.BlobQuery) {
	q.Where(storedblob.ImageMetaNotNil()).Select(storedblob.FieldImageMeta)
}

func preview(id, name, kind, header string, digest *string, object *ent.Blob) GridPreview {
	p := GridPreview{ID: id, Name: name, Kind: kind}
	if kind == "image" && digest != nil {
		p.ImageRevision = *digest
		if object != nil {
			p.ImagePreview = imagePreview(object.ImageMeta)
		}
	}
	if header != "" {
		_, p.Title, p.Description, _ = documentMetadata(header)
	}
	return p
}

// Rank only eligible children of the requested parents, before fetching their metadata.
func coverRows(group string) func(*sql.Selector) {
	return func(q *sql.Selector) {
		id := q.C(file.FieldID)
		q.Where(sql.In(q.C(file.FieldMediaClass), "image", "page", "memory", "skill"))
		order := []string{sql.Desc(q.C(file.FieldModifiedAt)), sql.Desc(id)}
		rank := sql.RowNumber().PartitionBy(q.C(group)).OrderBy(order...)
		children := q.Clone().Select(id).AppendSelectExprAs(rank, "layer").As("children")
		top := sql.Dialect(q.Dialect()).Select(children.C(file.FieldID)).From(children).Where(sql.LTE(children.C("layer"), coverLayers))
		q.Where(sql.In(id, top)).OrderBy(order...)
	}
}

func (s *Store) GridPreviews(ctx context.Context, actor string, ids, trashIDs []string) (map[string]*GridPreview, error) {
	result := make(map[string]*GridPreview)
	err := s.db.Read(ctx, func(tx *ent.Tx) error {
		client := tx.Client()
		if len(ids) > 0 {
			access, err := s.libraryAccess(ctx, client, actor)
			if err != nil {
				return err
			}
			for batch := range slices.Chunk(ids, fileBatchSize) {
				if err := access.folderPreviews(ctx, client, batch, result); err != nil {
					return err
				}
			}
		}
		for batch := range slices.Chunk(trashIDs, fileBatchSize) {
			if err := trashPreviews(ctx, client, actor, batch, result); err != nil {
				return err
			}
		}
		return nil
	})
	return result, err
}

func (access libraryAccess) folderPreviews(ctx context.Context, client *ent.Client, batch []string, result map[string]*GridPreview) error {
	folders, err := access.base(client, "", false).Where(file.PublicIDIn(batch...), file.MediaClassEQ("folder")).
		Select(file.FieldID, file.FieldPublicID, file.FieldLibraryName).All(ctx)
	if err != nil {
		return err
	}
	parents := make([]int64, 0, len(folders))
	byParent := make(map[int64]*GridPreview)
	for _, f := range folders {
		p := &GridPreview{ID: f.PublicID, Kind: "folder", Name: f.LibraryName}
		result[f.PublicID] = p
		byParent[f.ID] = p
		parents = append(parents, f.ID)
	}
	if len(parents) == 0 {
		return nil
	}
	children, err := access.base(client, "", false).Where(file.LibraryParentIDIn(parents...), coverRows(file.FieldLibraryParentID)).
		WithBlob(previewBlob).Select(file.FieldLibraryParentID, file.FieldPublicID, file.FieldLibraryName, file.FieldMediaClass, file.FieldOkfHeader, file.FieldDigest).All(ctx)
	if err != nil {
		return err
	}
	for _, child := range children {
		p := byParent[child.LibraryParentID]
		p.Cover = append(p.Cover, preview(child.PublicID, child.LibraryName, child.MediaClass, child.OkfHeader, child.Digest, child.Edges.Blob))
	}
	return nil
}

func availableTrash(actor string) predicate.TrashItem {
	return trashitem.And(trashitem.AccountIDEQ(actor), trashitem.ExpiresAtGT(time.Now().UnixMilli()))
}

func trashPreviews(ctx context.Context, c *ent.Client, actor string, ids []string, result map[string]*GridPreview) error {
	items, err := c.TrashItem.Query().Where(availableTrash(actor), trashitem.IDIn(ids...)).All(ctx)
	if err != nil || len(items) == 0 {
		return err
	}
	roots := make([]predicate.TrashFile, 0, len(items))
	for _, item := range items {
		roots = append(roots, trashfile.And(trashfile.ItemIDEQ(item.ID), trashfile.PathEQ([]byte(item.Path))))
	}
	columns := []string{trashfile.FieldItemID, trashfile.FieldNodeID, trashfile.FieldPath, trashfile.FieldPublicID, trashfile.FieldMediaClass, trashfile.FieldOkfHeader, trashfile.FieldDigest}
	files, err := c.TrashFile.Query().Where(trashfile.Or(roots...)).WithBlob(previewBlob).Select(columns...).All(ctx)
	if err != nil {
		return err
	}
	var folders []predicate.TrashFile
	for _, f := range files {
		p := preview(f.PublicID, path.Base(string(f.Path)), f.MediaClass, f.OkfHeader, f.Digest, f.Edges.Blob)
		result[f.ItemID] = &p
		if f.MediaClass == "folder" {
			folders = append(folders, trashfile.And(trashfile.ItemIDEQ(f.ItemID), trashfile.LibraryParentIDEQ(f.NodeID)))
		}
	}
	if len(folders) == 0 {
		return nil
	}
	children, err := c.TrashFile.Query().Where(trashfile.Or(folders...), coverRows(trashfile.FieldItemID)).WithBlob(previewBlob).Select(columns...).All(ctx)
	if err != nil {
		return err
	}
	for _, f := range children {
		p := result[f.ItemID]
		p.Cover = append(p.Cover, preview(f.PublicID, path.Base(string(f.Path)), f.MediaClass, f.OkfHeader, f.Digest, f.Edges.Blob))
	}
	return nil
}
