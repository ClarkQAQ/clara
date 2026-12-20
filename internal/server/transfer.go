package server

import (
	"context"
	"io/fs"

	"clara/internal/blob"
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
	limit := s.Blobs.MaxUploadBytes()
	switch target.Kind {
	case "file":
	case "shared":
		if _, err := s.Blobs.SharedStat(ctx, account, target.EntryID, "/"); err != nil {
			return resolvedTransfer{}, err
		}
	case "conversation_upload":
		if !blob.IsConversationUploadPath(name) {
			return resolvedTransfer{}, fs.ErrInvalid
		}
	case "conversation_file":
		if !blob.IsConversationFilePath(name) {
			return resolvedTransfer{}, fs.ErrInvalid
		}
		scope = blob.ConversationFiles
	case "instructions":
		scope, name = blob.Instructions, blob.InstructionsPath
	case "resident_instructions":
		scope, name = blob.ResidentInstructions, blob.InstructionsPath
	case "memory":
		scope, name = blob.Memory, blob.MemoryPath
	case "project_instructions":
		var err error
		name, err = blob.ProjectInstructionsFile(ctx, s.Auth.DB.Client, account, target.Project)
		if err != nil {
			return resolvedTransfer{}, err
		}
	default:
		return resolvedTransfer{}, fs.ErrInvalid
	}
	name, err := blob.Clean(name)
	if err != nil {
		return resolvedTransfer{}, err
	}
	if name == "/" && target.Kind != "shared" {
		return resolvedTransfer{}, fs.ErrInvalid
	}
	return resolvedTransfer{store: s.Blobs.Scope(scope), name: name, limit: limit}, nil
}
