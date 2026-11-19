package knowledge

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"path"
	"strconv"
	"time"

	"clara-cloud/ent"
	"clara-cloud/ent/wikipage"
	"clara-cloud/ent/wikispace"
	"clara-cloud/internal/blob"
	"clara-cloud/internal/db/entstore"

	"clara-code/pkg/util/id"
)

type ListPagesInput struct {
	ParentID, Cursor string
	Trash            bool
}

type CreatePageInput struct {
	ParentID, Title, Description, Markdown string
	Tags                                   []string
}

type UpdatePageInput struct {
	BaseRevision                 int64
	ParentID, Title, Description string
	Tags                         []string
}

func (s *Service) ListPages(ctx context.Context, actor, spaceID string, input ListPagesInput) (PageList, error) {
	key := cursorKey("pages", actor, spaceID, input.ParentID, strconv.FormatBool(input.Trash))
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
			query.Where(wikipage.DeletedAtGT(0))
		} else {
			if input.ParentID != "" {
				if _, err := loadPage(ctx, tx.Client(), spaceID, input.ParentID, false); err != nil {
					return err
				}
			}
			query.Where(wikipage.DeletedAtEQ(0), wikipage.ParentIDEQ(input.ParentID))
		}
		pages, err := query.Select(wikipage.FieldID, wikipage.FieldSpaceID, wikipage.FieldParentID,
			wikipage.FieldTitle, wikipage.FieldDescription, wikipage.FieldTags, wikipage.FieldRevision,
			wikipage.FieldCreatedAt, wikipage.FieldUpdatedAt, wikipage.FieldDeletedAt).
			Order(ent.Asc(wikipage.FieldID)).Limit(pageSize + 1).All(ctx)
		if err != nil {
			return err
		}
		if len(pages) > pageSize {
			pages = pages[:pageSize]
			result.NextCursor = encodeCursor(key, pages[pageSize-1].ID)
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
	ctx = entstore.WithoutDebugLogging(ctx)
	title, description, err := cleanLabels(input.Title, input.Description)
	if err != nil {
		return Page{}, err
	}
	tags, err := cleanTags(input.Tags)
	if err != nil {
		return Page{}, err
	}
	if err := cleanBody(input.Markdown, MaxMarkdownBytes); err != nil {
		return Page{}, err
	}
	var result Page
	err = s.pageWrite(ctx, spaceID, func(tx *ent.Tx, writer *blob.KnowledgeWriter) error {
		if _, _, err := authorizedSpace(ctx, tx.Client(), actor, spaceID, true, false); err != nil {
			return err
		}
		if err := validateParent(ctx, tx.Client(), spaceID, "", input.ParentID); err != nil {
			return err
		}
		document, err := ParseEditorMarkdown(input.Markdown)
		if err != nil {
			return err
		}
		now := time.Now().UnixMilli()
		row, err := tx.WikiPage.Create().SetID(id.New("wiki_page")).SetSpaceID(spaceID).SetParentID(input.ParentID).
			SetTitle(title).SetDescription(description).SetTags(tags).SetDocument(document).SetCreatedAt(now).SetUpdatedAt(now).Save(ctx)
		if err != nil {
			return err
		}
		result = toPage(row)
		result.Markdown = input.Markdown
		if err := writer.Write(pageVersionPath(spaceID, row.ID, 0), []byte(input.Markdown)); err != nil {
			return err
		}
		person, err := tx.Account.Get(ctx, actor)
		if err != nil {
			return err
		}
		if err := tx.WikiRevision.Create().SetID(id.New("wiki_revision")).SetPageID(row.ID).SetAuthorID(actor).
			SetAuthorName(person.DisplayName).SetKind("create").SetOperationID("").SetRequestHash("").SetClientID("").
			SetBaseRevision(0).SetRevision(0).SetSteps(nil).SetCreatedAt(now).Exec(ctx); err != nil {
			return err
		}
		return s.indexPage(ctx, tx, &result)
	})
	return result, err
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
		content, err = s.Blobs.KnowledgeContent(ctx, tx.Client(), space.OwnerID, pageVersionPath(spaceID, pageID, page.Revision))
		if err == nil {
			result = toPage(page)
		}
		return err
	})
	if err != nil {
		return Page{}, err
	}
	result.Markdown, err = s.readMarkdown(ctx, content)
	return result, err
}

func (s *Service) readMarkdown(ctx context.Context, content blob.DownloadContent) (string, error) {
	reader, err := s.Blobs.OpenDownload(ctx, content)
	if err != nil {
		return "", err
	}
	defer reader.Close()
	body, err := io.ReadAll(reader)
	return string(body), err
}

func (s *Service) UpdatePage(ctx context.Context, actor, spaceID, pageID string, input UpdatePageInput) (Page, error) {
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
	err = s.pageWrite(ctx, spaceID, func(tx *ent.Tx, writer *blob.KnowledgeWriter) error {
		page, err := authorizedPage(ctx, tx.Client(), actor, spaceID, pageID, true)
		if err != nil {
			return err
		}
		if page.Revision != input.BaseRevision {
			return ErrConflict
		}
		if page.ParentID != input.ParentID {
			if err := validateParent(ctx, tx.Client(), spaceID, pageID, input.ParentID); err != nil {
				return err
			}
		}
		page, err = tx.WikiPage.UpdateOneID(page.ID).SetParentID(input.ParentID).SetTitle(title).
			SetDescription(description).SetTags(tags).SetUpdatedAt(time.Now().UnixMilli()).Save(ctx)
		if err != nil {
			return err
		}
		body, err := writer.Read(pageVersionPath(spaceID, pageID, page.Revision))
		if err != nil {
			return err
		}
		result = toPage(page)
		result.Markdown = string(body)
		return s.indexPage(ctx, tx, &result)
	})
	return result, err
}

func validateParent(ctx context.Context, client *ent.Client, spaceID, pageID, parentID string) error {
	const maxDepth = 64
	for depth := 0; parentID != ""; depth++ {
		if parentID == pageID || depth == maxDepth {
			return fs.ErrInvalid
		}
		parent, err := loadPage(ctx, client, spaceID, parentID, false)
		if err != nil {
			return err
		}
		parentID = parent.ParentID
	}
	return nil
}

func pageVersionPath(spaceID, pageID string, revision int64) string {
	return path.Join("/", spaceID, pageID, strconv.FormatInt(revision, 10)+".md")
}

func (s *Service) DeletePage(ctx context.Context, actor, spaceID, pageID string) error {
	return s.setDeletedPage(ctx, actor, spaceID, pageID, true)
}

func (s *Service) RestorePage(ctx context.Context, actor, spaceID, pageID string) error {
	return s.setDeletedPage(ctx, actor, spaceID, pageID, false)
}

func (s *Service) setDeletedPage(ctx context.Context, actor, spaceID, pageID string, deleting bool) error {
	return s.ownerWrite(ctx, spaceID, func(tx *ent.Tx) error {
		if _, _, err := authorizedSpace(ctx, tx.Client(), actor, spaceID, true, false); err != nil {
			return err
		}
		page, err := loadPage(ctx, tx.Client(), spaceID, pageID, !deleting)
		if err != nil {
			return err
		}
		now := time.Now().UnixMilli()
		var deletedAt int64
		if deleting {
			hasChildren, err := tx.WikiPage.Query().Where(wikipage.SpaceIDEQ(spaceID), wikipage.ParentIDEQ(pageID),
				wikipage.DeletedAtEQ(0)).Exist(ctx)
			if err != nil {
				return err
			}
			if hasChildren {
				return ErrNotEmpty
			}
			deletedAt = now
		} else if err := validateParent(ctx, tx.Client(), spaceID, pageID, page.ParentID); err != nil {
			return err
		}
		return tx.WikiPage.UpdateOneID(pageID).SetDeletedAt(deletedAt).SetUpdatedAt(now).Exec(ctx)
	})
}

// PurgeExpired removes a bounded batch of trashed metadata and owner Blob
// references after the configured library retention.
func (s *Service) PurgeExpired(ctx context.Context, now time.Time) error {
	expired := now.Add(-s.Blobs.TrashRetention()).UnixMilli()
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
		if err := writer.Remove(path.Join("/", spaceID)); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		return tx.WikiSpace.DeleteOneID(spaceID).Exec(ctx)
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
		if err := writer.Remove(path.Join("/", spaceID, pageID)); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		return tx.WikiPage.DeleteOneID(pageID).Exec(ctx)
	})
}
