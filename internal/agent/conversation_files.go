package agent

import (
	"context"
	"slices"

	"clara/internal/agentfs"
	"clara/internal/blob"
	"clara/internal/db/ent"
)

func (s *Service) captureInputFiles(ctx context.Context, tx *ent.Tx, chat *ent.Conversation, root, submission string, files []MessageAttachment) ([]MessageAttachment, error) {
	if files == nil {
		return nil, nil
	}
	captured := make([]MessageAttachment, 0, len(files))
	for _, item := range files {
		if blob.ChatFileID(item.Path) == "" {
			if _, allowed := agentfs.WorkspaceName(root, item.Path); !allowed {
				return nil, ErrInvalid
			}
		}
		ref, err := s.Blobs.ReferenceChatInput(ctx, tx, chat, item.Path, submission)
		if err != nil {
			return nil, err
		}
		item.SourcePath, item.Path = item.Path, ref.Path
		item.Directory = ref.Directory
		captured = append(captured, item)
	}
	return captured, nil
}

func originalAttachmentPath(file MessageAttachment) string {
	if file.SourcePath != "" {
		return file.SourcePath
	}
	return file.Path
}

func sameInputFiles(previous, requested []MessageAttachment) bool {
	return slices.EqualFunc(previous, requested, func(saved, input MessageAttachment) bool {
		return saved.Name == input.Name && (saved.Path == input.Path || originalAttachmentPath(saved) == input.Path)
	})
}

func unquotedInputFiles(files []MessageAttachment) []MessageAttachment {
	var unquoted []MessageAttachment
	for _, file := range files {
		if !file.Quoted {
			unquoted = append(unquoted, file)
		}
	}
	return unquoted
}
