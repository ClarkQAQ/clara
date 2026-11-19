package knowledge

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io/fs"
	"math"
	"strconv"
	"time"

	"clara-cloud/ent"
	"clara-cloud/ent/wikipage"
	"clara-cloud/ent/wikirevision"
	"clara-cloud/internal/blob"
	"clara-cloud/internal/db/entstore"

	"clara-code/pkg/util/id"
)

type ApplyInput struct {
	BaseRevision          int64
	OperationID, ClientID string
	Steps                 []json.RawMessage
}

type StepBatch struct {
	FromRevision, ToRevision int64
	ClientID                 string
	Steps                    []json.RawMessage
}

type ApplyResult struct {
	Page  Page
	Batch StepBatch
}

type SavePageInput struct {
	BaseRevision                    int64
	OperationID, ClientID, Markdown string
}

type Revision struct {
	Revision, CreatedAt    int64
	Kind, Author, Markdown string
}

type RevisionList struct {
	Revisions  []Revision
	NextCursor string
}

type editInput struct {
	baseRevision                      int64
	operationID, clientID, kind, hash string
	steps                             func(*blob.KnowledgeWriter, *ent.WikiPage) ([]json.RawMessage, error)
}

const maxCollaborationLookback = 500
const historyGroupWindow = time.Minute

func (s *Service) Apply(ctx context.Context, actor, spaceID, pageID string, input ApplyInput) (ApplyResult, error) {
	if len(input.Steps) == 0 || len(input.Steps) > maxSteps {
		return ApplyResult{}, fs.ErrInvalid
	}
	encoded, err := json.Marshal(input.Steps)
	if err != nil || len(encoded) > maxDocumentBytes {
		return ApplyResult{}, fs.ErrInvalid
	}
	return s.editPage(ctx, actor, spaceID, pageID, editInput{
		baseRevision: input.BaseRevision, operationID: input.OperationID, clientID: input.ClientID,
		kind: "edit", hash: requestHash(encoded),
		steps: func(*blob.KnowledgeWriter, *ent.WikiPage) ([]json.RawMessage, error) {
			return input.Steps, nil
		},
	})
}

func (s *Service) SavePage(ctx context.Context, actor, spaceID, pageID string, input SavePageInput) (Page, error) {
	if err := cleanBody(input.Markdown, MaxMarkdownBytes); err != nil {
		return Page{}, err
	}
	result, err := s.editPage(ctx, actor, spaceID, pageID, editInput{
		baseRevision: input.BaseRevision, operationID: input.OperationID, clientID: input.ClientID,
		kind: "agent", hash: requestHash([]byte(input.Markdown)),
		steps: func(_ *blob.KnowledgeWriter, page *ent.WikiPage) ([]json.RawMessage, error) {
			return ReplaceEditorMarkdown(page.Document, input.Markdown)
		},
	})
	return result.Page, err
}

func (s *Service) RestoreRevision(ctx context.Context, actor, spaceID, pageID string, revision, baseRevision int64, operationID string) (Page, error) {
	if revision < 0 || revision > baseRevision {
		return Page{}, fs.ErrInvalid
	}
	result, err := s.editPage(ctx, actor, spaceID, pageID, editInput{
		baseRevision: baseRevision, operationID: operationID, clientID: "restore", kind: "restore",
		hash: requestHash(strconv.AppendInt(nil, revision, 10)),
		steps: func(writer *blob.KnowledgeWriter, page *ent.WikiPage) ([]json.RawMessage, error) {
			body, err := writer.Read(pageVersionPath(spaceID, pageID, revision))
			if err != nil {
				return nil, err
			}
			return ReplaceEditorMarkdown(page.Document, string(body))
		},
	})
	return result.Page, err
}

func (s *Service) editPage(ctx context.Context, actor, spaceID, pageID string, input editInput) (ApplyResult, error) {
	ctx = entstore.WithoutDebugLogging(ctx)
	if input.baseRevision < 0 || !validOperation(input.operationID) || !validOperation(input.clientID) {
		return ApplyResult{}, fs.ErrInvalid
	}
	var result ApplyResult
	err := s.pageWrite(ctx, spaceID, func(tx *ent.Tx, writer *blob.KnowledgeWriter) error {
		if _, _, err := authorizedSpace(ctx, tx.Client(), actor, spaceID, true, false); err != nil {
			return err
		}
		page, err := loadPage(ctx, tx.Client(), spaceID, pageID, false)
		if err != nil {
			return err
		}
		receipt, err := tx.WikiRevision.Query().Where(wikirevision.PageIDEQ(pageID), wikirevision.OperationIDEQ(input.operationID)).Only(ctx)
		if err == nil {
			if receipt.AuthorID != actor || receipt.BaseRevision != input.baseRevision || receipt.ClientID != input.clientID ||
				receipt.RequestHash != input.hash || receipt.Kind != input.kind {
				return ErrConflict
			}
			body, err := writer.Read(pageVersionPath(spaceID, pageID, page.Revision))
			if err != nil {
				return err
			}
			result.Page = toPage(page)
			result.Page.Markdown = string(body)
			result.Batch = toBatch(receipt)
			return nil
		}
		if !ent.IsNotFound(err) {
			return err
		}
		if page.Revision != input.baseRevision {
			return ErrConflict
		}

		steps, err := input.steps(writer, page)
		if err != nil {
			return err
		}
		if len(steps) == 0 || page.Revision > math.MaxInt64-int64(len(steps)) {
			return fs.ErrInvalid
		}
		document, markdown, err := ApplyEditorSteps(page.Document, steps)
		if err != nil {
			return err
		}
		if err := cleanBody(markdown, MaxMarkdownBytes); err != nil {
			return err
		}
		now := time.Now().UnixMilli()
		groupedAt, err := groupVersion(ctx, tx, writer, page, actor, input.kind, now)
		if err != nil {
			return err
		}
		revision := page.Revision + int64(len(steps))
		if err := writer.Write(pageVersionPath(spaceID, pageID, revision), []byte(markdown)); err != nil {
			return err
		}
		person, err := tx.Account.Get(ctx, actor)
		if err != nil {
			return err
		}
		row, err := tx.WikiRevision.Create().SetID(id.New("wiki_revision")).SetPageID(pageID).SetAuthorID(actor).
			SetAuthorName(person.DisplayName).SetOperationID(input.operationID).SetRequestHash(input.hash).
			SetClientID(input.clientID).SetKind(input.kind).SetGroupedAt(groupedAt).
			SetBaseRevision(page.Revision).SetRevision(revision).
			SetSteps(steps).SetCreatedAt(now).Save(ctx)
		if err != nil {
			return err
		}
		updated, err := tx.WikiPage.UpdateOneID(pageID).SetDocument(document).SetRevision(revision).SetUpdatedAt(now).Save(ctx)
		if err != nil {
			return err
		}
		if err := releaseStepsBeforeLookback(ctx, tx, pageID, page.Revision, revision); err != nil {
			return err
		}
		result.Page = toPage(updated)
		result.Page.Markdown = markdown
		result.Batch = toBatch(row)
		return s.indexPage(ctx, tx, &result.Page)
	})
	return result, err
}

func releaseStepsBeforeLookback(ctx context.Context, tx *ent.Tx, pageID string, previous, current int64) error {
	cutoff := current - maxCollaborationLookback
	if cutoff < 1 {
		return nil
	}
	// Clear only batches that crossed the replay boundary in this edit.
	// A batch that straddles it is retained for complete ordered replay.
	return tx.WikiRevision.Update().Where(wikirevision.PageIDEQ(pageID),
		wikirevision.RevisionGT(max(0, previous-maxCollaborationLookback)), wikirevision.RevisionLTE(cutoff)).
		SetSteps([]json.RawMessage{}).Exec(ctx)
}

// Adjacent edits by one author share a visible version for at most one minute.
// The collaboration batch and receipt remain durable when its snapshot rolls up.
func groupVersion(ctx context.Context, tx *ent.Tx, writer *blob.KnowledgeWriter, page *ent.WikiPage, actor, kind string, now int64) (int64, error) {
	if kind != "edit" {
		return now, nil
	}
	previous, err := tx.WikiRevision.Query().Where(wikirevision.PageIDEQ(page.ID), wikirevision.RevisionEQ(page.Revision),
		wikirevision.KindEQ("edit"), wikirevision.AuthorIDEQ(actor),
		wikirevision.GroupedAtGT(now-historyGroupWindow.Milliseconds())).Only(ctx)
	if ent.IsNotFound(err) {
		return now, nil
	}
	if err != nil {
		return 0, err
	}
	if err := tx.WikiRevision.UpdateOneID(previous.ID).SetListed(false).Exec(ctx); err != nil {
		return 0, err
	}
	return previous.GroupedAt, writer.Remove(pageVersionPath(page.SpaceID, page.ID, previous.Revision))
}

func requestHash(body []byte) string {
	digest := sha256.Sum256(body)
	return hex.EncodeToString(digest[:])
}

func validOperation(value string) bool {
	cleaned, err := cleanField(value, 128, true)
	return err == nil && cleaned == value
}

func toBatch(row *ent.WikiRevision) StepBatch {
	return StepBatch{FromRevision: row.BaseRevision, ToRevision: row.Revision, ClientID: row.ClientID, Steps: row.Steps}
}

func (s *Service) PageSaveReceipt(ctx context.Context, actor, spaceID, pageID, operationID string) (int64, bool, error) {
	if !validOperation(operationID) {
		return 0, false, fs.ErrInvalid
	}
	var revision int64
	var found bool
	err := s.DB.Read(ctx, func(tx *ent.Tx) error {
		if _, err := authorizedPage(ctx, tx.Client(), actor, spaceID, pageID, false); err != nil {
			return err
		}
		row, err := tx.WikiRevision.Query().Where(wikirevision.PageIDEQ(pageID), wikirevision.OperationIDEQ(operationID),
			wikirevision.AuthorIDEQ(actor)).Only(ctx)
		if ent.IsNotFound(err) {
			return nil
		}
		if err != nil {
			return err
		}
		revision, found = row.Revision, true
		return nil
	})
	return revision, found, err
}

func (s *Service) Changes(ctx context.Context, actor, spaceID, pageID string, after int64) ([]StepBatch, error) {
	if after < 0 {
		return nil, fs.ErrInvalid
	}
	var batches []StepBatch
	err := s.DB.Read(ctx, func(tx *ent.Tx) error {
		if _, _, err := authorizedSpace(ctx, tx.Client(), actor, spaceID, false, false); err != nil {
			return err
		}
		page, err := tx.WikiPage.Query().Where(wikipage.IDEQ(pageID), wikipage.SpaceIDEQ(spaceID), wikipage.DeletedAtEQ(0)).
			Select(wikipage.FieldRevision).Only(ctx)
		if err != nil {
			return normalizeError(err)
		}
		if after == page.Revision {
			return nil
		}
		if after > page.Revision || page.Revision-after > maxCollaborationLookback {
			return ErrConflict
		}
		rows, err := tx.WikiRevision.Query().Where(wikirevision.PageIDEQ(pageID), wikirevision.RevisionGT(after)).
			Order(ent.Asc(wikirevision.FieldRevision)).Limit(pageSize).All(ctx)
		if err != nil {
			return err
		}
		if len(rows) == 0 || rows[0].BaseRevision != after {
			return ErrConflict
		}
		batches = make([]StepBatch, 0, len(rows))
		for _, row := range rows {
			batches = append(batches, toBatch(row))
		}
		return nil
	})
	return batches, err
}

func (s *Service) ListRevisions(ctx context.Context, actor, spaceID, pageID, cursor string) (RevisionList, error) {
	key := cursorKey("page_versions", actor, spaceID, pageID)
	after, err := decodeCursor(key, cursor)
	if err != nil {
		return RevisionList{}, err
	}
	var before int64
	if after != "" {
		before, err = strconv.ParseInt(after, 10, 64)
		if err != nil || before < 1 {
			return RevisionList{}, fs.ErrInvalid
		}
	}
	const versionPageSize = 10
	var result RevisionList
	var contents []blob.DownloadContent
	err = s.DB.Read(ctx, func(tx *ent.Tx) error {
		space, _, err := authorizedSpace(ctx, tx.Client(), actor, spaceID, false, false)
		if err != nil {
			return err
		}
		if _, err := loadPage(ctx, tx.Client(), spaceID, pageID, false); err != nil {
			return err
		}
		query := tx.WikiRevision.Query().Where(wikirevision.PageIDEQ(pageID), wikirevision.ListedEQ(true))
		if after != "" {
			query.Where(wikirevision.RevisionLT(before))
		}
		rows, err := query.Select(wikirevision.FieldRevision, wikirevision.FieldCreatedAt, wikirevision.FieldKind, wikirevision.FieldAuthorName).
			Order(ent.Desc(wikirevision.FieldRevision)).Limit(versionPageSize + 1).All(ctx)
		if err != nil {
			return err
		}
		if len(rows) > versionPageSize {
			rows = rows[:versionPageSize]
			result.NextCursor = encodeCursor(key, strconv.FormatInt(rows[versionPageSize-1].Revision, 10))
		}
		result.Revisions = make([]Revision, 0, len(rows))
		for _, row := range rows {
			content, err := s.Blobs.KnowledgeContent(ctx, tx.Client(), space.OwnerID, pageVersionPath(spaceID, pageID, row.Revision))
			if err != nil {
				return err
			}
			contents = append(contents, content)
			result.Revisions = append(result.Revisions, Revision{
				Revision: row.Revision, Kind: row.Kind, Author: row.AuthorName, CreatedAt: row.CreatedAt,
			})
		}
		return nil
	})
	if err != nil {
		return RevisionList{}, err
	}
	for i, content := range contents {
		result.Revisions[i].Markdown, err = s.readMarkdown(ctx, content)
		if err != nil {
			return RevisionList{}, err
		}
	}
	return result, nil
}
