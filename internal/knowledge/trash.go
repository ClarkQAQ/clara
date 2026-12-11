package knowledge

import (
	"cmp"
	"context"
	"errors"
	"io/fs"
	"path"
	"slices"
	"strconv"
	"strings"
	"time"

	"clara/internal/apperror"
	"clara/internal/blob"
	"clara/internal/db/ent"
	"clara/internal/db/ent/predicate"
	"clara/internal/db/ent/sharelink"
	"clara/internal/db/ent/storagegrant"
	"clara/internal/db/ent/wikipage"
	"clara/internal/db/ent/wikispace"

	"entgo.io/ent/dialect/sql"
)

type TrashItem struct {
	SpaceID, PageID, Name, SpaceName string
	DeletedAt, MetadataRevision      int64
	CanPurge                         bool
}

type TrashList struct {
	Items      []TrashItem
	NextCursor string
}

type trashPosition struct {
	deletedAt int64
	kind      string
	id        string
}

func (item TrashItem) position() trashPosition {
	if item.PageID != "" {
		return trashPosition{item.DeletedAt, "page", item.PageID}
	}
	return trashPosition{item.DeletedAt, "space", item.SpaceID}
}

func decodeTrashPosition(key, cursor string) (trashPosition, error) {
	raw, err := decodeCursor(key, cursor)
	if err != nil || raw == "" {
		return trashPosition{}, err
	}
	timestamp, suffix, found := strings.Cut(raw, ":")
	if !found {
		return trashPosition{}, fs.ErrInvalid
	}
	kind, id, found := strings.Cut(suffix, ":")
	deletedAt, err := strconv.ParseInt(timestamp, 10, 64)
	if !found || id == "" || deletedAt <= 0 || err != nil || (kind != "page" && kind != "space") {
		return trashPosition{}, fs.ErrInvalid
	}
	return trashPosition{deletedAt, kind, id}, nil
}

func (p trashPosition) encode(key string) string {
	return encodeCursor(key, strconv.FormatInt(p.deletedAt, 10)+":"+p.kind+":"+p.id)
}

func compareTrashItems(a, b TrashItem) int {
	pa, pb := a.position(), b.position()
	return cmp.Or(cmp.Compare(pb.deletedAt, pa.deletedAt), cmp.Compare(pa.kind, pb.kind), cmp.Compare(pa.id, pb.id))
}

func wikiSpaceWritableBy(actor string) predicate.WikiSpace {
	return wikispace.Or(wikispace.OwnerIDEQ(actor), func(selector *sql.Selector) {
		members := sql.Table(storagegrant.Table)
		shared := sql.Select(members.C(storagegrant.FieldNodeID)).From(members).Where(sql.And(
			sql.EQ(members.C(storagegrant.FieldAccountID), actor),
			sql.EQ(members.C(storagegrant.FieldRole), RoleEditor),
			sql.GT(members.C(storagegrant.FieldJoinedAt), 0),
		))
		selector.Where(sql.In(selector.C(wikispace.FieldStorageNodeID), shared))
	})
}

func (s *Service) ListTrash(ctx context.Context, actor, cursor string) (TrashList, error) {
	return s.BrowseTrash(ctx, actor, cursor, pageSize)
}

func (s *Service) BrowseTrash(ctx context.Context, actor, cursor string, limit int) (TrashList, error) {
	return s.searchTrash(ctx, actor, "", cursor, limit)
}

func (s *Service) SearchTrash(ctx context.Context, actor, term, cursor string) (TrashList, error) {
	return s.searchTrash(ctx, actor, term, cursor, pageSize)
}

func (s *Service) searchTrash(ctx context.Context, actor, term, cursor string, limit int) (TrashList, error) {
	if limit < 1 || limit > pageSize {
		return TrashList{}, fs.ErrInvalid
	}
	term = strings.TrimSpace(term)
	key := cursorKey("wiki_trash", actor)
	if term != "" {
		key = cursorKey("wiki_trash", actor, term)
	}
	after, err := decodeTrashPosition(key, cursor)
	if err != nil {
		return TrashList{}, err
	}
	var result TrashList
	err = s.DB.Read(ctx, func(tx *ent.Tx) error {
		if err := AuthorizeAccount(ctx, tx.Client(), actor); err != nil {
			return err
		}
		cutoff := s.trashCutoff(time.Now())
		spaces := tx.WikiSpace.Query().Where(wikispace.OwnerIDEQ(actor), wikispace.DeletedAtGT(cutoff))
		pages := tx.WikiPage.Query().Where(wikipage.DeletedAtGT(cutoff),
			wikipage.HasSpaceWith(wikispace.DeletedAtEQ(0), wikiSpaceWritableBy(actor)))
		if term != "" {
			spaces.Where(wikispace.NameContainsFold(term))
			pages.Where(wikipage.TitleContainsFold(term))
		}
		if after.deletedAt != 0 {
			if after.kind == "space" {
				spaces.Where(wikispace.Or(wikispace.DeletedAtLT(after.deletedAt),
					wikispace.And(wikispace.DeletedAtEQ(after.deletedAt), wikispace.IDGT(after.id))))
				pages.Where(wikipage.DeletedAtLT(after.deletedAt))
			} else {
				spaces.Where(wikispace.DeletedAtLTE(after.deletedAt))
				pages.Where(wikipage.Or(wikipage.DeletedAtLT(after.deletedAt),
					wikipage.And(wikipage.DeletedAtEQ(after.deletedAt), wikipage.IDGT(after.id))))
			}
		}
		spaceRows, err := spaces.Select(wikispace.FieldID, wikispace.FieldName, wikispace.FieldDeletedAt, wikispace.FieldMetadataRevision).
			Order(ent.Desc(wikispace.FieldDeletedAt), ent.Asc(wikispace.FieldID)).Limit(limit + 1).All(ctx)
		if err != nil {
			return err
		}
		pageRows, err := pages.Select(wikipage.FieldID, wikipage.FieldSpaceID, wikipage.FieldTitle, wikipage.FieldDeletedAt, wikipage.FieldMetadataRevision).
			WithSpace(func(query *ent.WikiSpaceQuery) {
				query.Select(wikispace.FieldID, wikispace.FieldOwnerID, wikispace.FieldName)
			}).Order(ent.Desc(wikipage.FieldDeletedAt), ent.Asc(wikipage.FieldID)).Limit(limit + 1).All(ctx)
		if err != nil {
			return err
		}
		result.Items = make([]TrashItem, 0, len(spaceRows)+len(pageRows))
		for _, row := range spaceRows {
			result.Items = append(result.Items, TrashItem{SpaceID: row.ID, Name: row.Name, DeletedAt: row.DeletedAt, MetadataRevision: row.MetadataRevision, CanPurge: true})
		}
		for _, row := range pageRows {
			space, err := row.Edges.SpaceOrErr()
			if err != nil {
				return err
			}
			result.Items = append(result.Items, TrashItem{SpaceID: row.SpaceID, PageID: row.ID, Name: row.Title,
				SpaceName: space.Name, DeletedAt: row.DeletedAt, MetadataRevision: row.MetadataRevision, CanPurge: space.OwnerID == actor})
		}
		slices.SortFunc(result.Items, compareTrashItems)
		if len(result.Items) > limit {
			result.Items = result.Items[:limit]
			result.NextCursor = result.Items[limit-1].position().encode(key)
		}
		return nil
	})
	return result, err
}

func (s *Service) trashCutoff(now time.Time) int64 {
	return max(0, now.Add(-s.Blobs.TrashRetention()).UnixMilli())
}

func (s *Service) PurgeTrash(ctx context.Context, actor, spaceID, pageID string) error {
	if spaceID == "" {
		return fs.ErrInvalid
	}
	return s.pageWrite(ctx, spaceID, func(tx *ent.Tx, writer *blob.KnowledgeWriter) error {
		if err := requireOwner(ctx, tx.Client(), actor, spaceID, pageID == ""); err != nil {
			if errors.Is(err, fs.ErrPermission) {
				return apperror.Wrap(err, "knowledge_trash_owner_required", "Only the space owner can permanently delete trash items", nil)
			}
			return err
		}
		if pageID == "" {
			return removeTrashedSpace(ctx, tx, writer, spaceID)
		}
		page, err := loadPage(ctx, tx.Client(), spaceID, pageID, true)
		if err != nil {
			return err
		}
		return removeTrashedPage(ctx, tx, writer, page)
	})
}

func (s *Service) ClearTrash(ctx context.Context, actor string) error {
	cutoff := time.Now().UnixMilli()
	for {
		var removed int
		err := s.Blobs.WriteKnowledge(ctx, actor, func(tx *ent.Tx, writer *blob.KnowledgeWriter) error {
			if err := AuthorizeAccount(ctx, tx.Client(), actor); err != nil {
				return err
			}
			spaces, err := tx.WikiSpace.Query().Where(wikispace.OwnerIDEQ(actor), wikispace.DeletedAtGT(0),
				wikispace.DeletedAtLTE(cutoff)).Limit(pageSize).IDs(ctx)
			if err != nil {
				return err
			}
			for _, spaceID := range spaces {
				if err := removeTrashedSpace(ctx, tx, writer, spaceID); err != nil {
					return err
				}
			}
			removed = len(spaces)
			if removed == pageSize {
				return nil
			}
			pages, err := tx.WikiPage.Query().Where(wikipage.DeletedAtGT(0), wikipage.DeletedAtLTE(cutoff),
				wikipage.HasSpaceWith(wikispace.OwnerIDEQ(actor), wikispace.DeletedAtEQ(0))).
				Select(wikipage.FieldID, wikipage.FieldSpaceID).Limit(pageSize - removed).All(ctx)
			if err != nil {
				return err
			}
			for _, page := range pages {
				if err := removeTrashedPage(ctx, tx, writer, page); err != nil {
					return err
				}
			}
			removed += len(pages)
			return nil
		})
		if err != nil || removed < pageSize {
			return normalizeError(err)
		}
	}
}

func removeTrashedSpace(ctx context.Context, tx *ent.Tx, writer *blob.KnowledgeWriter, spaceID string) error {
	space, err := tx.WikiSpace.Get(ctx, spaceID)
	if err != nil {
		return err
	}
	if _, err := tx.StorageGrant.Delete().Where(storagegrant.NodeIDEQ(space.StorageNodeID), storagegrant.OwnerIDEQ(space.OwnerID)).Exec(ctx); err != nil {
		return err
	}
	if err := writer.Remove(path.Join("/", spaceID)); err != nil {
		if !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		if _, err := tx.ShareLink.Delete().Where(sharelink.NodeIDEQ(space.StorageNodeID), sharelink.OwnerIDEQ(space.OwnerID)).Exec(ctx); err != nil {
			return err
		}
	}
	return tx.WikiSpace.DeleteOneID(spaceID).Exec(ctx)
}

func removeTrashedPage(ctx context.Context, tx *ent.Tx, writer *blob.KnowledgeWriter, page *ent.WikiPage) error {
	if err := writer.Remove(pageRootPath(page.SpaceID, page.ID)); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return tx.WikiPage.DeleteOneID(page.ID).Exec(ctx)
}

func (s *Service) AuthorizeTrashReference(ctx context.Context, actor, spaceID, pageID string) error {
	return s.DB.Read(ctx, func(tx *ent.Tx) error {
		return s.AuthorizeTrashReferenceWithClient(ctx, tx.Client(), actor, spaceID, pageID)
	})
}

func (s *Service) AuthorizeTrashReferenceWithClient(ctx context.Context, client *ent.Client, actor, spaceID, pageID string) error {
	cutoff := s.trashCutoff(time.Now())
	if pageID == "" {
		space, _, err := authorizedSpace(ctx, client, actor, spaceID, false, true)
		if err != nil {
			return err
		}
		if space.DeletedAt <= cutoff {
			return fs.ErrNotExist
		}
		return nil
	}
	if _, _, err := authorizedSpace(ctx, client, actor, spaceID, true, false); err != nil {
		return err
	}
	page, err := loadPage(ctx, client, spaceID, pageID, true)
	if err != nil {
		return err
	}
	if page.DeletedAt <= cutoff {
		return fs.ErrNotExist
	}
	return nil
}
