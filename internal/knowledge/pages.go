package knowledge

import (
	"context"
	"errors"
	"io/fs"
	"path"
	"strconv"
	"time"

	"clara/internal/blob"
	"clara/internal/db/ent"
	"clara/internal/db/ent/wikipage"
	"clara/internal/db/ent/wikispace"
	"clara/internal/db/entstore"

	"clara/internal/id"
)

type ListPagesInput struct {
	ParentID, Cursor string
	Trash            bool
	Limit            int
}

type CreatePageInput struct {
	ParentID, Title, Description, Markdown string
	Tags                                   []string
	entryID                                string
}

type UpdatePageInput struct {
	BaseRevision                 int64
	BaseMetadataRevision         *int64
	ParentID, Title, Description string
	Tags                         []string
}

var pageSummaryFields = []string{
	wikipage.FieldID, wikipage.FieldSpaceID, wikipage.FieldTitle, wikipage.FieldDescription, wikipage.FieldTags,
	wikipage.FieldRevision, wikipage.FieldCreatedAt, wikipage.FieldUpdatedAt, wikipage.FieldDeletedAt, wikipage.FieldMetadataRevision,
}

func (s *Service) ListPages(ctx context.Context, actor, spaceID string, input ListPagesInput) (PageList, error) {
	limit := input.Limit
	if limit == 0 {
		limit = pageSize
	}
	if limit < 1 || limit > pageSize || input.ParentID != "" {
		return PageList{}, fs.ErrInvalid
	}
	// Keep existing cursors issued for the space's page list valid.
	key := cursorKey("pages", actor, spaceID, "", strconv.FormatBool(input.Trash))
	after, err := decodeCursor(key, input.Cursor)
	if err != nil {
		return PageList{}, err
	}
	var result PageList
	err = s.DB.Read(ctx, func(tx *ent.Tx) error {
		if _, _, err := authorizedSpace(ctx, tx.Client(), actor, spaceID, input.Trash, false); err != nil {
			return err
		}
		query := tx.WikiPage.Query().Where(wikipage.SpaceIDEQ(spaceID), wikipage.IDGT(after))
		if input.Trash {
			query.Where(wikipage.DeletedAtGT(s.trashCutoff(time.Now())))
		} else {
			query.Where(wikipage.DeletedAtEQ(0))
		}
		pages, err := query.Select(pageSummaryFields...).
			Order(ent.Asc(wikipage.FieldID)).Limit(limit + 1).All(ctx)
		if err != nil {
			return err
		}
		if len(pages) > limit {
			pages = pages[:limit]
			result.NextCursor = encodeCursor(key, pages[limit-1].ID)
		}
		result.Pages = make([]Page, 0, len(pages))
		for _, row := range pages {
			result.Pages = append(result.Pages, toPageSummary(row))
		}
		return nil
	})
	return result, err
}

func (s *Service) CreatePage(ctx context.Context, actor, spaceID string, input CreatePageInput) (Page, error) {
	if input.ParentID != "" {
		return Page{}, fs.ErrInvalid
	}
	ctx = entstore.WithoutDebugLogging(ctx)
	var result Page
	err := s.pageWrite(ctx, spaceID, func(tx *ent.Tx, writer *blob.KnowledgeWriter) error {
		var err error
		result, err = s.createPage(ctx, tx, writer, actor, spaceID, input)
		return err
	})
	return result, err
}

func (s *Service) createPage(ctx context.Context, tx *ent.Tx, writer *blob.KnowledgeWriter, actor, spaceID string, input CreatePageInput) (Page, error) {
	ctx = entstore.WithoutDebugLogging(ctx)
	title, description, err := cleanLabels(input.Title, input.Description)
	if err != nil {
		return Page{}, err
	}
	tags, err := cleanTags(input.Tags)
	if err != nil {
		return Page{}, err
	}
	if err := cleanBody(input.Markdown, s.Blobs.Limits().WikiBytes); err != nil {
		return Page{}, err
	}
	var result Page
	if _, _, err := authorizedSpace(ctx, tx.Client(), actor, spaceID, true, false); err != nil {
		return Page{}, err
	}
	document, err := ParseEditorMarkdown(ctx, input.Markdown)
	if err != nil {
		return Page{}, err
	}
	now := time.Now().UnixMilli()
	pageID := input.entryID
	if pageID == "" {
		pageID = id.New("wiki_page")
	}
	row, err := tx.WikiPage.Create().SetID(pageID).SetSpaceID(spaceID).
		SetTitle(title).SetDescription(description).SetTags(tags).SetDocument(document).SetCreatedAt(now).SetUpdatedAt(now).Save(ctx)
	if err != nil {
		return Page{}, err
	}
	result = toPage(row)
	result.Markdown = input.Markdown
	current := newOKF(pageDocumentType, title, description, tags, input.Markdown)
	raw, err := current.bytes()
	if err != nil {
		return Page{}, err
	}
	if err := writer.Write(pageDocumentPath(spaceID, row.ID), raw); err != nil {
		return Page{}, err
	}
	if err := syncDocumentMeta(writer, pageDocumentPath(spaceID, row.ID), &current); err != nil {
		return Page{}, err
	}
	if err := writer.Mkdir(path.Join(pageRootPath(spaceID, row.ID), attachmentDirectory)); err != nil {
		return Page{}, err
	}
	if err := s.refreshPage(ctx, tx, nil, row); err != nil {
		return Page{}, err
	}
	return result, nil
}

func (s *Service) GetPage(ctx context.Context, actor, spaceID, pageID string) (Page, error) {
	var result Page
	var content blob.DownloadContent
	err := s.DB.Read(ctx, func(tx *ent.Tx) error {
		space, _, err := authorizedSpace(ctx, tx.Client(), actor, spaceID, false, false)
		if err != nil {
			return err
		}
		page, err := loadPage(ctx, tx.Client(), spaceID, pageID, false)
		if err != nil {
			return err
		}
		content, err = s.Blobs.KnowledgeContent(ctx, tx.Client(), space.OwnerID, pageDocumentPath(spaceID, pageID))
		if err == nil {
			result = toPage(page)
		}
		return err
	})
	if err != nil {
		return Page{}, err
	}
	var body []byte
	body, err = s.readContent(ctx, content)
	if err == nil {
		var doc okfDocument
		doc, err = parseOKF(body, pageDocumentType)
		result.Markdown = doc.body
	}
	return result, err
}

func (s *Service) readContent(ctx context.Context, content blob.DownloadContent) ([]byte, error) {
	return s.Blobs.ReadDownload(ctx, content)
}

func (s *Service) UpdatePage(ctx context.Context, actor, spaceID, pageID string, input UpdatePageInput) (Page, error) {
	if input.ParentID != "" {
		return Page{}, fs.ErrInvalid
	}
	ctx = entstore.WithoutDebugLogging(ctx)
	var result Page
	err := s.pageWrite(ctx, spaceID, func(tx *ent.Tx, writer *blob.KnowledgeWriter) error {
		var err error
		result, err = s.updatePage(ctx, tx, writer, actor, spaceID, pageID, input)
		return err
	})
	return result, err
}

func (s *Service) updatePage(ctx context.Context, tx *ent.Tx, writer *blob.KnowledgeWriter, actor, spaceID, pageID string, input UpdatePageInput) (Page, error) {
	ctx = entstore.WithoutDebugLogging(ctx)
	title, description, err := cleanLabels(input.Title, input.Description)
	if err != nil {
		return Page{}, err
	}
	tags, err := cleanTags(input.Tags)
	if err != nil {
		return Page{}, err
	}
	var result Page
	page, err := authorizedPage(ctx, tx.Client(), actor, spaceID, pageID, true)
	if err != nil {
		return Page{}, err
	}
	if page.Revision != input.BaseRevision || input.BaseMetadataRevision != nil && page.MetadataRevision != *input.BaseMetadataRevision {
		return Page{}, ErrConflict
	}
	current, err := readPageDocument(writer, spaceID, pageID)
	if err != nil {
		return Page{}, err
	}
	current.setLabels(title, description, tags)
	raw, err := current.bytes()
	if err != nil {
		return Page{}, err
	}
	if err := writer.Replace(pageDocumentPath(spaceID, pageID), raw); err != nil {
		return Page{}, err
	}
	if err := syncDocumentMeta(writer, pageDocumentPath(spaceID, pageID), &current); err != nil {
		return Page{}, err
	}
	updated, err := tx.WikiPage.UpdateOneID(page.ID).SetTitle(title).
		SetDescription(description).SetTags(tags).AddMetadataRevision(1).SetUpdatedAt(time.Now().UnixMilli()).Save(ctx)
	if err != nil {
		return Page{}, err
	}
	result = toPage(updated)
	result.Markdown = current.body
	if err := s.refreshPage(ctx, tx, page, updated); err != nil {
		return Page{}, err
	}
	return result, nil
}

func pageDocumentPath(spaceID, pageID string) string {
	return path.Join(pageRootPath(spaceID, pageID), pageDocumentName)
}

func pageRootPath(spaceID, pageID string) string {
	return path.Join("/", spaceID, pagesDirectory, pageID)
}

func readPageDocument(writer *blob.KnowledgeWriter, spaceID, pageID string) (okfDocument, error) {
	raw, err := writer.Read(pageDocumentPath(spaceID, pageID))
	if err != nil {
		return okfDocument{}, err
	}
	return parseOKF(raw, pageDocumentType)
}

func (s *Service) DeletePage(ctx context.Context, actor, spaceID, pageID string) error {
	return s.setDeletedPage(ctx, actor, spaceID, pageID, true)
}

func (s *Service) RestorePage(ctx context.Context, actor, spaceID, pageID string) error {
	return s.setDeletedPage(ctx, actor, spaceID, pageID, false)
}

func (s *Service) setDeletedPage(ctx context.Context, actor, spaceID, pageID string, deleting bool) error {
	return s.ownerWrite(ctx, spaceID, func(tx *ent.Tx) error {
		return s.setDeletedPageTx(ctx, tx, actor, spaceID, pageID, deleting)
	})
}

func (s *Service) setDeletedPageTx(ctx context.Context, tx *ent.Tx, actor, spaceID, pageID string, deleting bool) error {
	if _, _, err := authorizedSpace(ctx, tx.Client(), actor, spaceID, true, false); err != nil {
		return err
	}
	page, err := loadPage(ctx, tx.Client(), spaceID, pageID, !deleting)
	if err != nil {
		return err
	}
	now := time.Now()
	var deletedAt int64
	if deleting {
		deletedAt = now.UnixMilli()
	} else if page.DeletedAt <= s.trashCutoff(now) {
		return fs.ErrNotExist
	}
	if err := tx.WikiPage.UpdateOneID(pageID).SetDeletedAt(deletedAt).AddMetadataRevision(1).SetUpdatedAt(now.UnixMilli()).Exec(ctx); err != nil {
		return err
	}
	if deleting {
		return nil
	}
	return s.Blobs.RefreshKnowledgeNode(ctx, tx, pageDocumentPath(spaceID, pageID))
}

// PurgeExpired removes a bounded batch of trashed metadata and owner Blob
// references after the configured library retention.
func (s *Service) PurgeExpired(ctx context.Context, now time.Time) error {
	expired := s.trashCutoff(now)
	spaces, err := s.DB.WikiSpace.Query().Where(wikispace.DeletedAtGT(0), wikispace.DeletedAtLTE(expired)).
		Limit(pageSize).IDs(ctx)
	if err != nil {
		return err
	}
	for _, spaceID := range spaces {
		if err := s.purgeSpace(ctx, spaceID, expired); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	}
	pages, err := s.DB.WikiPage.Query().Where(wikipage.DeletedAtGT(0), wikipage.DeletedAtLTE(expired)).
		Select(wikipage.FieldID, wikipage.FieldSpaceID).Limit(pageSize).All(ctx)
	if err != nil {
		return err
	}
	for _, page := range pages {
		if err := s.purgePage(ctx, page.SpaceID, page.ID, expired); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	}
	return nil
}

func (s *Service) purgeSpace(ctx context.Context, spaceID string, expired int64) error {
	return s.pageWrite(ctx, spaceID, func(tx *ent.Tx, writer *blob.KnowledgeWriter) error {
		row, err := tx.WikiSpace.Get(ctx, spaceID)
		if err != nil {
			return err
		}
		if row.DeletedAt == 0 || row.DeletedAt > expired {
			return nil
		}
		return removeTrashedSpace(ctx, tx, writer, spaceID)
	})
}

func (s *Service) purgePage(ctx context.Context, spaceID, pageID string, expired int64) error {
	return s.pageWrite(ctx, spaceID, func(tx *ent.Tx, writer *blob.KnowledgeWriter) error {
		page, err := loadPage(ctx, tx.Client(), spaceID, pageID, true)
		if err != nil {
			return err
		}
		if page.DeletedAt > expired {
			return nil
		}
		return removeTrashedPage(ctx, tx, writer, page)
	})
}
