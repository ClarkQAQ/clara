package server

import (
	"context"
	"io/fs"

	"clara/internal/blob"
	"clara/internal/db/ent"
)

type transferTarget struct {
	Kind    string   `json:"kind"`
	Path    string   `json:"path,omitempty"`
	Project string   `json:"project,omitempty"`
	Name    string   `json:"name,omitempty"`
	IDs     []string `json:"ids,omitempty"`
	EntryID string   `json:"entryId,omitempty"`
}

type resolvedTransfer struct {
	store *blob.ScopedStore
	name  string
	limit int64
}

func (s *Server) resolveTransferTarget(ctx context.Context, account string, target transferTarget) (resolvedTransfer, error) {
	name, scope := target.Path, blob.Space
	limit := s.Blobs.MaxFileBytes()
	switch target.Kind {
	case "file":
	case "conversation_upload":
		if !blob.IsConversationUploadPath(name) {
			return resolvedTransfer{}, fs.ErrInvalid
		}
		scope = blob.ConversationFiles
	case "conversation_file":
		if !blob.IsConversationFilePath(name) {
			return resolvedTransfer{}, fs.ErrInvalid
		}
		scope = blob.ConversationFiles
	case "sticker":
		scope = blob.Stickers
	case "index":
		scope = blob.Index
		limit = s.Blobs.Scope(scope).MaxIndexDocumentBytes()
	case "instructions":
		scope, name = blob.Instructions, blob.InstructionsPath
	case "resident_instructions":
		scope, name = blob.ResidentInstructions, blob.InstructionsPath
	case "instructions_backup":
		scope, name = blob.LegacyInstructions, blob.InstructionsPath
	case "memory":
		scope, name = blob.Memory, blob.MemoryPath
	case "project_instructions":
		if _, err := ownedSidebarGroup(ctx, s.Auth.DB.Client, account, target.Project); err != nil {
			if ent.IsNotFound(err) {
				return resolvedTransfer{}, fs.ErrNotExist
			}
			return resolvedTransfer{}, err
		}
		scope, name = blob.ProjectInstructions, blob.ProjectInstructionsFile(target.Project)
	case "skills_zip":
		return resolvedTransfer{store: s.Blobs.Scope(blob.Skills), limit: blob.MaxTreeBytes}, nil
	case "pack_zip", "pack_sticker":
		return s.resolvePackUpload(ctx, account, target)
	default:
		return resolvedTransfer{}, fs.ErrInvalid
	}
	clean := blob.Clean
	if scope == blob.Index {
		clean = blob.CleanIndexDocumentPath
	}
	name, err := clean(name)
	if err != nil {
		return resolvedTransfer{}, err
	}
	if name == "/" {
		return resolvedTransfer{}, fs.ErrInvalid
	}
	return resolvedTransfer{store: s.Blobs.Scope(scope), name: name, limit: limit}, nil
}
