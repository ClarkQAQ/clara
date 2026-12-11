package agentfs

import (
	"context"
	"io/fs"
	"path"
	"slices"
	"strings"

	"clara/internal/blob"
)

// ConversationFile resolves authorized content for one active attachment.
func (n Namespace) ConversationFile(ctx context.Context, name string) (blob.DownloadContent, error) {
	if n.ConversationFiles == nil || (!blob.IsConversationFilePath(name) && !blob.IsLibraryAttachmentPath(name)) {
		return blob.DownloadContent{}, fs.ErrNotExist
	}
	content, err := n.conversationEntry(ctx, name)
	if err == nil && content.Mode.IsDir() {
		return blob.DownloadContent{}, fs.ErrInvalid
	}
	return content, err
}

func (n Namespace) conversationEntry(ctx context.Context, name string) (blob.DownloadContent, error) {
	files, err := n.ConversationFiles.Resolve(ctx, name)
	if err != nil {
		return blob.DownloadContent{}, err
	}
	if len(files) == 0 {
		return blob.DownloadContent{}, fs.ErrNotExist
	}
	return files[0], nil
}

func conversationDirectory(name string) blob.Entry {
	return blob.Entry{Path: name, Mode: fs.ModeDir | 0555}
}

func (n Namespace) statConversationFile(ctx context.Context, entry mountEntry) (blob.Entry, error) {
	if !entry.synthetic {
		content, err := n.conversationEntry(ctx, entry.virtual)
		return content.Entry, err
	}
	if entry.virtual != blob.LibraryFileRoot && entry.virtual != blob.ConversationFileRoot {
		files, err := n.ConversationFiles.Resolve(ctx, entry.virtual)
		if err != nil {
			return blob.Entry{}, err
		}
		if len(files) == 0 {
			return blob.Entry{}, fs.ErrNotExist
		}
	}
	return conversationDirectory(entry.virtual), nil
}

func (n Namespace) listConversationFiles(ctx context.Context, entry mountEntry) ([]blob.Entry, error) {
	if !entry.synthetic {
		if n.ConversationFiles.ListFolder != nil && blob.IsLibraryAttachmentPath(entry.virtual) {
			return n.ConversationFiles.ListFolder(ctx, entry.virtual)
		}
		if _, err := n.ConversationFile(ctx, entry.virtual); err != nil {
			return nil, err
		}
		return nil, fs.ErrInvalid
	}
	files, err := n.ConversationFiles.Resolve(ctx, entry.virtual)
	if err != nil {
		return nil, err
	}
	root := entry.virtual == blob.LibraryFileRoot || entry.virtual == blob.ConversationFileRoot
	if !root && len(files) == 0 {
		return nil, fs.ErrNotExist
	}
	result := make([]blob.Entry, 0, len(files))
	seen := make(map[string]bool)
	for _, file := range files {
		item := file.Entry
		if root {
			name := path.Dir(item.Path)
			if seen[name] {
				continue
			}
			seen[name] = true
			item = conversationDirectory(name)
		}
		result = append(result, item)
	}
	slices.SortFunc(result, func(a, b blob.Entry) int { return strings.Compare(a.Path, b.Path) })
	return result, nil
}
