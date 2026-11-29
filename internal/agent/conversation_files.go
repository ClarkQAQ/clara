package agent

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io/fs"
	"slices"

	"clara-cloud/ent"
	"clara-cloud/internal/agentfs"
	"clara-cloud/internal/blob"
)

func conversationAttachmentPath(key string, index int, name string) string {
	digest := sha256.Sum256(fmt.Appendf(nil, "%s\x00%d", key, index))
	return fmt.Sprintf("%s/%x/%s", blob.ConversationFileRoot, digest, name)
}

// forwardConversationFile reuses a file published here or creates an independent snapshot.
// The caller holds the account lock for both the lookup and the new message.
func (s *Service) forwardConversationFile(ctx context.Context, tx *ent.Tx, j job, title, source, target, revision string) (string, error) {
	files, err := s.conversationWorkspaceFiles(ctx, tx, j, source)
	if err != nil {
		return "", err
	}
	if len(files) != 1 {
		return "", fs.ErrNotExist
	}
	content := files[0]
	if revision != "" && content.Revision != revision {
		return "", blob.ErrVersionConflict
	}
	own, err := s.Blobs.PublishedConversationFile(ctx, tx, j.account, j.conversation, source)
	if err != nil {
		return "", err
	}
	if own {
		return source, nil
	}
	if err := s.Blobs.SnapshotConversationFile(ctx, tx, j.account, j.conversation, title, target, content); err != nil {
		return "", err
	}
	return target, nil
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
		captured = append(captured, MessageAttachment{Path: target, Name: item.Name, SourcePath: item.Path, MIME: item.MIME, Quoted: item.Quoted})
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
