package agent

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"slices"

	"clara-cloud/ent"
	"clara-cloud/ent/message"
	"clara-cloud/internal/agentfs"
	"clara-cloud/internal/blob"
)

func conversationAttachmentPath(key string, index int, name string) string {
	digest := sha256.Sum256(fmt.Appendf(nil, "%s\x00%d", key, index))
	return fmt.Sprintf("%s/%x/%s", blob.ConversationFileRoot, digest, name)
}

func (s *Service) captureInputFiles(ctx context.Context, tx *ent.Tx, chat *ent.Conversation, root, key, submission string, files []MessageAttachment) ([]MessageAttachment, error) {
	if files == nil {
		return nil, nil
	}
	captured := make([]MessageAttachment, 0, len(files))
	for i, item := range files {
		scope := blob.Space
		target := conversationAttachmentPath(key, i, item.Name)
		if blob.IsConversationFilePath(item.Path) {
			_, err := s.Blobs.ConversationFileOrigin(ctx, tx, chat.AccountID, item.Path)
			if err == nil {
				scope, target = blob.ConversationFiles, item.Path
			} else if !errors.Is(err, fs.ErrNotExist) {
				return nil, err
			}
		}
		if scope == blob.Space {
			if _, allowed := agentfs.WorkspaceName(root, item.Path); !allowed {
				return nil, ErrInvalid
			}
		}
		if err := s.Blobs.AttachConversationFile(ctx, tx, chat.AccountID, chat.ID, chat.Title, item.Path, target, scope, submission); err != nil {
			return nil, err
		}
		captured = append(captured, MessageAttachment{Path: target, Name: item.Name, SourcePath: item.Path})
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

// Inherited attachments are visible to the branch even though their list entry
// still belongs to the conversation in which they were sent.
func (s *Service) inheritedAttachment(ctx context.Context, j job, name string) (bool, error) {
	chat, err := s.Get(ctx, j.account, j.conversation)
	if err != nil || chat.BranchAfterMessageSequence == 0 {
		return false, err
	}
	rows, err := s.DB.Message.Query().Where(message.ConversationIDEQ(chat.ID), message.IDLTE(chat.BranchAfterMessageSequence)).
		Select(message.FieldRole, message.FieldBody, message.FieldAttachments).All(ctx)
	if err != nil {
		return false, err
	}
	for _, row := range rows {
		if row.Role == "attachment" {
			var item attachment
			if json.Unmarshal([]byte(row.Body), &item) == nil && item.Path == name {
				return true, nil
			}
		}
		var files []MessageAttachment
		if json.Unmarshal(row.Attachments, &files) != nil {
			continue
		}
		for _, item := range files {
			if item.Path == name {
				return true, nil
			}
		}
	}
	return false, nil
}
