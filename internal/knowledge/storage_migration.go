package knowledge

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"path"
	"strconv"
	"strings"

	"clara/internal/blob"
	"clara/internal/db/ent"
	"clara/internal/db/ent/storagegrant"
	"clara/internal/db/ent/wikicomment"
	"clara/internal/db/ent/wikimember"
	"clara/internal/db/ent/wikipage"
	"clara/internal/db/ent/wikirevision"
	"clara/internal/db/ent/wikispace"
	"clara/internal/db/entstore"
)

// MigrateStorage converts the current Markdown and removes superseded snapshots.
// The server runs it before exposing the account tree or starting object GC.
func (s *Service) MigrateStorage(ctx context.Context) error {
	ctx = entstore.WithoutDebugLogging(ctx)
	var after string
	for {
		spaces, err := s.DB.WikiSpace.Query().Where(wikispace.IDGT(after), wikispace.StorageNodeIDEQ(0)).
			Order(ent.Asc(wikispace.FieldID)).Limit(pageSize).IDs(ctx)
		if err != nil || len(spaces) == 0 {
			return err
		}
		for _, spaceID := range spaces {
			if err := s.migrateSpaceStorage(ctx, spaceID); err != nil {
				return fmt.Errorf("migrate knowledge space %q: %w", spaceID, err)
			}
		}
		after = spaces[len(spaces)-1]
	}
}

func (s *Service) migrateSpaceStorage(ctx context.Context, spaceID string) error {
	if err := s.pageWrite(ctx, spaceID, func(tx *ent.Tx, writer *blob.KnowledgeWriter) error {
		space, err := tx.WikiSpace.Get(ctx, spaceID)
		if err != nil {
			return err
		}
		if _, err := writer.Stat(spaceDocumentPath(spaceID)); errors.Is(err, fs.ErrNotExist) {
			doc := newOKF(spaceDocumentType, space.Name, space.Description, nil, "")
			raw, err := doc.bytes()
			if err != nil {
				return err
			}
			if err := writer.WriteMigrated(spaceDocumentPath(spaceID), raw); err != nil {
				return err
			}
			if err := syncDocumentMeta(writer, spaceDocumentPath(spaceID), &doc); err != nil {
				return err
			}
		} else if err != nil {
			return err
		}
		return writer.Mkdir(path.Join("/", spaceID, pagesDirectory))
	}); err != nil {
		return err
	}
	var after string
	for {
		pages, err := s.DB.WikiPage.Query().Where(wikipage.SpaceIDEQ(spaceID), wikipage.IDGT(after)).
			Order(ent.Asc(wikipage.FieldID)).Limit(pageSize).IDs(ctx)
		if err != nil {
			return err
		}
		if len(pages) == 0 {
			break
		}
		if err := s.pageWrite(ctx, spaceID, func(tx *ent.Tx, writer *blob.KnowledgeWriter) error {
			for _, pageID := range pages {
				if err := s.migratePageStorage(ctx, tx, writer, spaceID, pageID); err != nil {
					return fmt.Errorf("migrate knowledge page %q: %w", pageID, err)
				}
			}
			return nil
		}); err != nil {
			return err
		}
		after = pages[len(pages)-1]
	}
	return s.ownerWrite(ctx, spaceID, func(tx *ent.Tx) error {
		return migrateSpaceGrants(ctx, tx, spaceID)
	})
}

func migrateSpaceGrants(ctx context.Context, tx *ent.Tx, spaceID string) error {
	space, err := tx.WikiSpace.Get(ctx, spaceID)
	if err != nil || space.StorageNodeID != 0 {
		return err
	}
	node, err := spaceRootNode(ctx, tx.Client(), space)
	if err != nil {
		return err
	}
	rows, err := tx.WikiMember.Query().Where(wikimember.SpaceIDEQ(spaceID)).All(ctx)
	if err != nil {
		return err
	}
	for _, row := range rows {
		if err := tx.StorageGrant.Create().SetNodeID(node).SetOwnerID(space.OwnerID).SetAccountID(row.AccountID).
			SetRole(row.Role).SetCreatedAt(row.CreatedAt).SetJoinedAt(row.JoinedAt).
			OnConflictColumns(storagegrant.FieldNodeID, storagegrant.FieldAccountID).Ignore().Exec(ctx); err != nil {
			return err
		}
	}
	if _, err := tx.WikiMember.Delete().Where(wikimember.SpaceIDEQ(spaceID)).Exec(ctx); err != nil {
		return err
	}
	return tx.WikiSpace.UpdateOneID(spaceID).SetStorageNodeID(node).Exec(ctx)
}

func (s *Service) migratePageStorage(ctx context.Context, tx *ent.Tx, writer *blob.KnowledgeWriter, spaceID, pageID string) error {
	current := pageDocumentPath(spaceID, pageID)
	_, err := writer.Stat(current)
	if !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	page, err := tx.WikiPage.Get(ctx, pageID)
	if err != nil {
		return err
	}
	body, err := writer.Read(pageVersionPath(spaceID, pageID, page.Revision))
	if err != nil {
		return err
	}
	if err := writer.Move(path.Join("/", spaceID, pageID), pageRootPath(spaceID, pageID)); err != nil {
		return err
	}
	doc := newOKF(pageDocumentType, page.Title, page.Description, page.Tags, string(body))
	raw, err := doc.bytes()
	if err != nil {
		return err
	}
	if err := writer.WriteMigrated(current, raw); err != nil {
		return err
	}
	if err := syncDocumentMeta(writer, current, &doc); err != nil {
		return err
	}
	if err := writer.Mkdir(path.Join(path.Dir(current), attachmentDirectory)); err != nil {
		return err
	}
	entries, err := writer.List(path.Dir(current))
	if err != nil {
		return err
	}
	for _, entry := range entries {
		base, ok := strings.CutSuffix(path.Base(entry.Path), ".md")
		revision, parseErr := strconv.ParseInt(base, 10, 64)
		if ok && parseErr == nil && revision >= 0 && !entry.Mode.IsDir() {
			if err := writer.Remove(entry.Path); err != nil {
				return err
			}
		}
	}
	if _, err := tx.WikiComment.Delete().Where(wikicomment.PageIDEQ(pageID)).Exec(ctx); err != nil {
		return err
	}
	if _, err := tx.WikiRevision.Update().Where(wikirevision.PageIDEQ(pageID)).SetListed(false).Save(ctx); err != nil {
		return err
	}
	if cutoff := page.Revision - maxCollaborationLookback; cutoff > 0 {
		if _, err := tx.WikiRevision.Update().Where(wikirevision.PageIDEQ(pageID), wikirevision.RevisionLTE(cutoff)).SetSteps([]json.RawMessage{}).Save(ctx); err != nil {
			return err
		}
	}
	projection := toPage(page)
	projection.Markdown = doc.body
	return s.indexPage(ctx, tx, &projection)
}
