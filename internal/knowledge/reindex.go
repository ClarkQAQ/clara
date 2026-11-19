package knowledge

import (
	"context"
	"errors"
	"fmt"
	"io/fs"

	"clara-cloud/ent"
	"clara-cloud/ent/wikipage"
	"clara-cloud/ent/wikisearchdocument"
	"clara-cloud/ent/wikispace"
	"clara-cloud/internal/blob"
	"clara-cloud/internal/db/entstore"

	"entgo.io/ent/dialect/sql"
)

func (s *Service) RepairSearchIndex(ctx context.Context, limit int) (int, error) {
	if limit < 1 || limit > 200 {
		return 0, fs.ErrInvalid
	}
	ctx = entstore.WithoutDebugLogging(ctx)
	pages, err := s.DB.WikiPage.Query().Where(wikipage.DeletedAtEQ(0), wikipage.HasSpaceWith(wikispace.DeletedAtEQ(0)),
		func(q *sql.Selector) {
			documents := sql.Table(wikisearchdocument.Table)
			projection := sql.Select(documents.C(wikisearchdocument.FieldPageID)).From(documents).
				Where(sql.ColumnsEQ(documents.C(wikisearchdocument.FieldPageID), q.C(wikipage.FieldID)))
			q.Where(sql.Not(sql.Exists(projection)))
		}).Select(wikipage.FieldID, wikipage.FieldSpaceID).Order(ent.Asc(wikipage.FieldID)).Limit(limit).All(ctx)
	if err != nil {
		return 0, err
	}

	var repaired int
	var failures error
	for _, candidate := range pages {
		changed, err := s.repairSearchPage(ctx, candidate.SpaceID, candidate.ID)
		switch {
		case err != nil:
			failures = errors.Join(failures, err)
		case changed:
			repaired++
		}
		if ctx.Err() != nil {
			return repaired, errors.Join(failures, ctx.Err())
		}
	}
	return repaired, failures
}

func (s *Service) repairSearchPage(ctx context.Context, spaceID, pageID string) (bool, error) {
	var repaired bool
	var contentError error
	err := s.pageWrite(ctx, spaceID, func(tx *ent.Tx, writer *blob.KnowledgeWriter) error {
		page, err := tx.WikiPage.Query().Where(wikipage.IDEQ(pageID), wikipage.SpaceIDEQ(spaceID), wikipage.DeletedAtEQ(0),
			wikipage.HasSpaceWith(wikispace.DeletedAtEQ(0))).Only(ctx)
		if ent.IsNotFound(err) {
			return nil
		}
		if err != nil {
			return err
		}
		indexed, err := tx.WikiSearchDocument.Query().Where(wikisearchdocument.PageIDEQ(pageID)).Exist(ctx)
		if err != nil || indexed {
			return err
		}
		body, err := writer.Read(pageVersionPath(spaceID, pageID, page.Revision))
		if err != nil {
			contentError = fmt.Errorf("repair wiki search projection for %q: %w", pageID, err)
			return contentError
		}
		current := toPage(page)
		current.Markdown = string(body)
		if err := s.indexPage(ctx, tx, &current); err != nil {
			return err
		}
		repaired = true
		return nil
	})
	// A space can be purged after candidate selection. A missing live page
	// body is an integrity error, surfaced to the caller in that case.
	if contentError == nil && errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	return repaired && err == nil, err
}
