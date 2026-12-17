package knowledge

import (
	"context"
	"encoding/json"
	"io/fs"
	"time"

	"clara/internal/blob"
	"clara/internal/db/ent"
	"clara/internal/db/ent/wikioperation"
	"clara/internal/db/entstore"
)

type Mutation struct {
	Action               string    `json:"action"`
	SpaceID              string    `json:"space_id,omitempty"`
	PageID               string    `json:"page_id,omitempty"`
	LibraryFolderID      string    `json:"library_folder_id,omitempty"`
	ParentID             *string   `json:"parent_id,omitempty"`
	Name                 *string   `json:"name,omitempty"`
	Title                *string   `json:"title,omitempty"`
	Description          *string   `json:"description,omitempty"`
	Tags                 *[]string `json:"tags,omitempty"`
	Markdown             string    `json:"markdown,omitempty"`
	BaseMetadataRevision *int64    `json:"base_metadata_revision,omitempty"`
}

type MutationResult struct {
	Action           string `json:"action"`
	SpaceID          string `json:"space_id"`
	PageID           string `json:"page_id,omitempty"`
	EntryID          string `json:"entry_id,omitempty"`
	Revision         int64  `json:"revision"`
	MetadataRevision int64  `json:"metadata_revision"`
	Deleted          bool   `json:"deleted"`
}

// Mutate commits the content change and its opaque tool receipt together.
func (s *Service) Mutate(ctx context.Context, actor, operationID string, input Mutation) (MutationResult, error) {
	ctx = entstore.WithoutDebugLogging(ctx)
	if err := AuthorizeAccount(ctx, s.DB.Client, actor); err != nil {
		return MutationResult{}, err
	}
	if !validOperation(operationID) || mutationValue(input.ParentID) != "" {
		return MutationResult{}, fs.ErrInvalid
	}
	switch input.Action {
	case "create_space", "update_space", "trash_space", "restore_space", "create_page", "update_page", "trash_page", "restore_page":
	default:
		return MutationResult{}, fs.ErrInvalid
	}
	raw, err := json.Marshal(input)
	if err != nil {
		return MutationResult{}, err
	}
	hash := requestHash(raw)
	var result MutationResult
	if receipt, found, err := s.readMutation(ctx, s.DB.Client, actor, operationID, input.Action, hash); err != nil || found {
		return receipt, err
	}
	owner := actor
	if input.Action != "create_space" {
		owner, err = s.ownerOf(ctx, input.SpaceID)
	} else if input.LibraryFolderID != "" {
		ctx, err = s.Blobs.LibraryLocation(ctx, actor, input.LibraryFolderID)
	}
	if err != nil {
		return result, err
	}
	err = s.Blobs.WriteKnowledge(ctx, owner, func(tx *ent.Tx, writer *blob.KnowledgeWriter) error {
		if err := AuthorizeAccount(ctx, tx.Client(), actor); err != nil {
			return err
		}
		receipt, found, err := s.readMutation(ctx, tx.Client(), actor, operationID, input.Action, hash)
		if err != nil {
			return err
		}
		if found {
			result = receipt
			return nil
		}
		result, err = s.mutate(ctx, tx, writer, actor, input)
		if err != nil {
			return err
		}
		saved, err := json.Marshal(result)
		if err != nil {
			return err
		}
		return tx.WikiOperation.Create().SetID(operationID).SetAccountID(actor).SetAction(input.Action).
			SetRequestHash(hash).SetResult(saved).SetCreatedAt(time.Now().UnixMilli()).Exec(ctx)
	})
	return result, normalizeError(err)
}

func (s *Service) readMutation(ctx context.Context, client *ent.Client, actor, operationID, action, hash string) (MutationResult, bool, error) {
	var result MutationResult
	row, err := client.WikiOperation.Query().Where(wikioperation.IDEQ(operationID)).Only(ctx)
	if ent.IsNotFound(err) {
		return result, false, nil
	}
	if err != nil {
		return result, false, err
	}
	if row.AccountID != actor || action != "" && row.Action != action || hash != "" && row.RequestHash != hash {
		return result, false, ErrConflict
	}
	err = json.Unmarshal(row.Result, &result)
	return result, err == nil, err
}

func (s *Service) MutationReceipt(ctx context.Context, actor, operationID string) (MutationResult, bool, error) {
	return s.MutationReceiptWithClient(ctx, s.DB.Client, actor, operationID)
}

func (s *Service) MutationReceiptWithClient(ctx context.Context, client *ent.Client, actor, operationID string) (MutationResult, bool, error) {
	if !validOperation(operationID) {
		return MutationResult{}, false, fs.ErrInvalid
	}
	if err := AuthorizeAccount(ctx, client, actor); err != nil {
		return MutationResult{}, false, err
	}
	return s.readMutation(ctx, client, actor, operationID, "", "")
}

func mutationValue[T any](value *T) (out T) {
	if value != nil {
		return *value
	}
	return out
}

func checkMetadataRevision(current int64, expected *int64) error {
	if expected == nil || *expected < 0 || current != *expected {
		return ErrConflict
	}
	return nil
}

func (s *Service) mutate(ctx context.Context, tx *ent.Tx, writer *blob.KnowledgeWriter, actor string, in Mutation) (MutationResult, error) {
	result := MutationResult{Action: in.Action, SpaceID: in.SpaceID, PageID: in.PageID}
	switch in.Action {
	case "create_space":
		space, err := s.createSpace(ctx, tx, writer, actor, "", mutationValue(in.Name), mutationValue(in.Description))
		if err != nil {
			return result, err
		}
		result.SpaceID, result.MetadataRevision = space.ID, space.MetadataRevision
		result.EntryID, err = blob.PublicFileID(ctx, tx.Client(), space.storageNodeID)
		return result, err
	case "update_space":
		current, _, err := authorizedSpace(ctx, tx.Client(), actor, in.SpaceID, false, false)
		if err != nil {
			return result, err
		}
		if err := checkMetadataRevision(current.MetadataRevision, in.BaseMetadataRevision); err != nil {
			return result, err
		}
		name, description := current.Name, current.Description
		if in.Name != nil {
			name = *in.Name
		}
		if in.Description != nil {
			description = *in.Description
		}
		space, err := s.updateSpace(ctx, tx, writer, actor, in.SpaceID, name, description, in.BaseMetadataRevision, nil)
		if err != nil {
			return result, err
		}
		result.MetadataRevision = space.MetadataRevision
	case "trash_space", "restore_space":
		restoring := in.Action == "restore_space"
		current, _, err := authorizedSpace(ctx, tx.Client(), actor, in.SpaceID, false, restoring)
		if err != nil {
			return result, err
		}
		if err := checkMetadataRevision(current.MetadataRevision, in.BaseMetadataRevision); err != nil {
			return result, err
		}
		if restoring && current.DeletedAt <= s.trashCutoff(time.Now()) {
			return result, fs.ErrNotExist
		}
		if err := s.setDeletedSpaceTx(ctx, tx, actor, in.SpaceID, !restoring); err != nil {
			return result, err
		}
		result.MetadataRevision, result.Deleted = current.MetadataRevision+1, !restoring
	case "create_page":
		page, err := s.createPage(ctx, tx, writer, actor, in.SpaceID, CreatePageInput{
			Title: mutationValue(in.Title), Description: mutationValue(in.Description),
			Tags: mutationValue(in.Tags), Markdown: in.Markdown,
		})
		if err != nil {
			return result, err
		}
		result.PageID, result.Revision, result.MetadataRevision = page.ID, page.Revision, page.MetadataRevision
		entry, err := writer.Stat(pageDocumentPath(page.SpaceID, page.ID))
		result.EntryID = entry.ID
		return result, err
	case "update_page":
		current, err := authorizedPage(ctx, tx.Client(), actor, in.SpaceID, in.PageID, true)
		if err != nil {
			return result, err
		}
		if err := checkMetadataRevision(current.MetadataRevision, in.BaseMetadataRevision); err != nil {
			return result, err
		}
		input := UpdatePageInput{BaseRevision: current.Revision, BaseMetadataRevision: in.BaseMetadataRevision,
			Title: current.Title, Description: current.Description, Tags: current.Tags}
		if in.Title != nil {
			input.Title = *in.Title
		}
		if in.Description != nil {
			input.Description = *in.Description
		}
		if in.Tags != nil {
			input.Tags = *in.Tags
		}
		page, err := s.updatePage(ctx, tx, writer, actor, in.SpaceID, in.PageID, input)
		if err != nil {
			return result, err
		}
		result.Revision, result.MetadataRevision = page.Revision, page.MetadataRevision
	case "trash_page", "restore_page":
		restoring := in.Action == "restore_page"
		if _, _, err := authorizedSpace(ctx, tx.Client(), actor, in.SpaceID, true, false); err != nil {
			return result, err
		}
		current, err := loadPage(ctx, tx.Client(), in.SpaceID, in.PageID, restoring)
		if err != nil {
			return result, err
		}
		if err := checkMetadataRevision(current.MetadataRevision, in.BaseMetadataRevision); err != nil {
			return result, err
		}
		if err := s.setDeletedPageTx(ctx, tx, actor, in.SpaceID, in.PageID, !restoring); err != nil {
			return result, err
		}
		result.Revision, result.MetadataRevision, result.Deleted = current.Revision, current.MetadataRevision+1, !restoring
	}
	return result, nil
}

func (s *Service) MatchMutationReceipt(ctx context.Context, actor, operationID, action, hash string) (MutationResult, bool, error) {
	if !validOperation(operationID) {
		return MutationResult{}, false, fs.ErrInvalid
	}
	if err := AuthorizeAccount(ctx, s.DB.Client, actor); err != nil {
		return MutationResult{}, false, err
	}
	return s.readMutation(ctx, s.DB.Client, actor, operationID, action, hash)
}
