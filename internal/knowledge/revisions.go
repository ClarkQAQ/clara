package knowledge

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io/fs"
	"math"
	"time"

	"clara/internal/blob"
	"clara/internal/db/ent"
	"clara/internal/db/ent/wikipage"
	"clara/internal/db/ent/wikirevision"
	"clara/internal/db/entstore"

	"clara/internal/id"
)

type ApplyInput struct {
	BaseRevision          int64
	OperationID, ClientID string
	Steps                 []json.RawMessage
	Markdown              *string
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
	ReceiptHash                     string
}

type editInput struct {
	baseRevision                      int64
	operationID, clientID, kind, hash string
	receiptHash                       string
	steps                             []json.RawMessage
	markdown                          *string
}

const maxCollaborationLookback = 500

func (s *Service) Apply(ctx context.Context, actor, spaceID, pageID string, input ApplyInput) (ApplyResult, error) {
	if input.Markdown != nil {
		if len(input.Steps) != 0 {
			return ApplyResult{}, fs.ErrInvalid
		}
		return s.editPage(ctx, actor, spaceID, pageID, editInput{
			baseRevision: input.BaseRevision, operationID: input.OperationID, clientID: input.ClientID,
			kind: "markdown", hash: requestHash([]byte(*input.Markdown)), markdown: input.Markdown,
		})
	}
	if len(input.Steps) == 0 || len(input.Steps) > maxSteps {
		return ApplyResult{}, fs.ErrInvalid
	}
	encoded, err := json.Marshal(input.Steps)
	if err != nil || len(encoded) > maxDocumentBytes {
		return ApplyResult{}, fs.ErrInvalid
	}
	return s.editPage(ctx, actor, spaceID, pageID, editInput{
		baseRevision: input.BaseRevision, operationID: input.OperationID, clientID: input.ClientID,
		kind: "edit", hash: requestHash(encoded), steps: input.Steps,
	})
}

func (s *Service) SavePage(ctx context.Context, actor, spaceID, pageID string, input SavePageInput) (Page, error) {
	result, err := s.editPage(ctx, actor, spaceID, pageID, editInput{
		baseRevision: input.BaseRevision, operationID: input.OperationID, clientID: input.ClientID,
		kind: "agent", hash: requestHash([]byte(input.Markdown)), receiptHash: input.ReceiptHash,
		markdown: &input.Markdown,
	})
	return result.Page, err
}

func (s *Service) editPage(ctx context.Context, actor, spaceID, pageID string, input editInput) (ApplyResult, error) {
	ctx = entstore.WithoutDebugLogging(ctx)
	if input.baseRevision < 0 || !validOperation(input.operationID) || !validOperation(input.clientID) {
		return ApplyResult{}, fs.ErrInvalid
	}
	if input.markdown != nil {
		if err := cleanBody(*input.markdown, MaxMarkdownBytes); err != nil {
			return ApplyResult{}, err
		}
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
		if input.receiptHash != "" {
			if _, _, err := s.readMutation(ctx, tx.Client(), actor, input.operationID, "edit_page", input.receiptHash); err != nil {
				return err
			}
		}
		receipt, err := tx.WikiRevision.Query().Where(wikirevision.PageIDEQ(pageID), wikirevision.OperationIDEQ(input.operationID)).Only(ctx)
		if err == nil {
			if receipt.AuthorID != actor || receipt.BaseRevision != input.baseRevision || receipt.ClientID != input.clientID ||
				receipt.RequestHash != input.hash || receipt.Kind != input.kind {
				return ErrConflict
			}
			current, err := readPageDocument(writer, spaceID, pageID)
			if err != nil {
				return err
			}
			result.Page = toPage(page)
			result.Page.Markdown = current.body
			result.Batch = toBatch(receipt)
			return nil
		}
		if !ent.IsNotFound(err) {
			return err
		}
		if page.Revision != input.baseRevision {
			return ErrConflict
		}

		steps := input.steps
		if input.markdown != nil {
			steps, err = ReplaceEditorMarkdown(page.Document, *input.markdown)
			if err != nil {
				return err
			}
		}
		if len(steps) == 0 || page.Revision > math.MaxInt64-int64(len(steps)) {
			return fs.ErrInvalid
		}
		document, markdown, err := applyEditorSteps(page.Document, steps, input.markdown)
		if err != nil {
			return err
		}
		if err := cleanBody(markdown, MaxMarkdownBytes); err != nil {
			return err
		}
		current, err := readPageDocument(writer, spaceID, pageID)
		if err != nil {
			return err
		}
		current.body = markdown
		raw, err := current.bytes()
		if err != nil {
			return err
		}
		if err := writer.Replace(pageDocumentPath(spaceID, pageID), raw); err != nil {
			return err
		}
		now := time.Now().UnixMilli()
		row, err := recordSteps(ctx, tx, page, actor, input.operationID, input.clientID, input.kind, input.hash, steps, now)
		if err != nil {
			return err
		}
		revision := row.Revision
		updated, err := tx.WikiPage.UpdateOneID(pageID).SetDocument(document).SetRevision(revision).SetUpdatedAt(now).Save(ctx)
		if err != nil {
			return err
		}
		result.Page = toPage(updated)
		result.Page.Markdown = markdown
		result.Batch = toBatch(row)
		if err := s.refreshPage(ctx, tx, page, updated); err != nil {
			return err
		}
		if input.receiptHash != "" {
			receipt, err := json.Marshal(MutationResult{Action: "edit_page", SpaceID: spaceID, PageID: pageID, Revision: revision, MetadataRevision: page.MetadataRevision})
			if err != nil {
				return err
			}
			return tx.WikiOperation.Create().SetID(input.operationID).SetAccountID(actor).SetAction("edit_page").
				SetRequestHash(input.receiptHash).SetResult(receipt).SetCreatedAt(now).Exec(ctx)
		}
		return nil
	})
	return result, err
}

func recordSteps(ctx context.Context, tx *ent.Tx, page *ent.WikiPage, actor, operationID, clientID, kind, hash string, steps []json.RawMessage, now int64) (*ent.WikiRevision, error) {
	if len(steps) == 0 || page.Revision > math.MaxInt64-int64(len(steps)) {
		return nil, fs.ErrInvalid
	}
	row, err := tx.WikiRevision.Create().SetID(id.New("wiki_revision")).SetPageID(page.ID).SetAuthorID(actor).
		SetOperationID(operationID).SetRequestHash(hash).SetClientID(clientID).SetKind(kind).
		SetListed(false).SetBaseRevision(page.Revision).SetRevision(page.Revision + int64(len(steps))).
		SetSteps(steps).SetCreatedAt(now).Save(ctx)
	if err != nil {
		return nil, err
	}
	return row, releaseStepsBeforeLookback(ctx, tx, page.ID, page.Revision, row.Revision)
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

func (s *Service) FindPageSaveReceipt(ctx context.Context, actor, operationID string) (MutationResult, bool, error) {
	return s.FindPageSaveReceiptWithClient(ctx, s.DB.Client, actor, operationID)
}

func (s *Service) FindPageSaveReceiptWithClient(ctx context.Context, client *ent.Client, actor, operationID string) (MutationResult, bool, error) {
	if err := AuthorizeAccount(ctx, client, actor); err != nil {
		return MutationResult{}, false, err
	}
	row, err := client.WikiRevision.Query().Where(wikirevision.OperationIDEQ(operationID), wikirevision.AuthorIDEQ(actor)).WithPage().Only(ctx)
	if ent.IsNotFound(err) {
		return MutationResult{}, false, nil
	}
	if err != nil {
		return MutationResult{}, false, err
	}
	page := row.Edges.Page
	return MutationResult{Action: "edit_page", SpaceID: page.SpaceID, PageID: page.ID, Revision: row.Revision, MetadataRevision: page.MetadataRevision}, true, nil
}
