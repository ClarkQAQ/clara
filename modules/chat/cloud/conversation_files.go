package conversation

import (
	"context"
	"slices"

	ent "clara/ent/cloud"
	chatlog "clara/internal/selected/chat/cloud/history"
)

func (s *Service) captureInputFiles(ctx context.Context, tx *ent.Tx, chat *ent.Conversation, root, submission string, files []chatlog.MessageAttachment) ([]chatlog.MessageAttachment, error) {
	if files == nil {
		return nil, nil
	}
	captured := make([]chatlog.MessageAttachment, 0, len(files))
	for _, item := range files {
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

func originalAttachmentPath(file chatlog.MessageAttachment) string {
	if file.SourcePath != "" {
		return file.SourcePath
	}
	return file.Path
}

func sameInputFiles(previous, requested []chatlog.MessageAttachment) bool {
	return slices.EqualFunc(previous, requested, func(saved, input chatlog.MessageAttachment) bool {
		return saved.Name == input.Name && (saved.Path == input.Path || originalAttachmentPath(saved) == input.Path)
	})
}

func unquotedInputFiles(files []chatlog.MessageAttachment) []chatlog.MessageAttachment {
	var unquoted []chatlog.MessageAttachment
	for _, file := range files {
		if !file.Quoted {
			unquoted = append(unquoted, file)
		}
	}
	return unquoted
}
