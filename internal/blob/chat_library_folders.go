package blob

import (
	"context"
	"errors"
	"io/fs"
	"path"
	"strconv"
	"strings"

	"clara/internal/db/ent"
	conversationrow "clara/internal/db/ent/conversation"
	ref "clara/internal/db/ent/conversationfilereference"
	"clara/internal/db/ent/file"
	"entgo.io/ent/dialect/sql"
)

// IsLibraryAttachmentPath includes paths inside a referenced folder.
func IsLibraryAttachmentPath(name string) bool {
	id, _ := libraryAttachmentPath(name)
	return id != ""
}

func libraryAttachmentPath(name string) (string, string) {
	tail, ok := strings.CutPrefix(name, LibraryFileRoot+"/")
	if !ok {
		return "", ""
	}
	id, tail, ok := strings.Cut(tail, "/")
	if !ok || !ValidFileID(id) {
		return "", ""
	}
	label, relative, _ := strings.Cut(tail, "/")
	if label == "" {
		return "", ""
	}
	return id, relative
}

func (s *Store) chatAttachmentContent(ctx context.Context, tx *ent.Tx, actor, conversation, name string) (DownloadContent, error) {
	id, relative := libraryAttachmentPath(name)
	root, err := s.chatAttachmentNode(ctx, tx, actor, conversation, file.PublicIDEQ(id), false, true)
	if err != nil {
		return DownloadContent{}, err
	}
	if root.LibraryKind != "folder" {
		if relative != "" {
			return DownloadContent{}, fs.ErrNotExist
		}
		return chatFileContent(ctx, tx, root)
	}
	node, err := s.chatFolderNode(ctx, tx, actor, conversation, root, relative)
	if err != nil {
		return DownloadContent{}, err
	}
	entry := nodeEntry(node)
	entry.Path = name
	entry.Mode &^= 0222
	content := DownloadContent{Entry: entry.Entry, Sensitive: actor != root.AccountID}
	if entry.digest != nil {
		content.Revision, content.checksum = *entry.digest, entry.checksum
	}
	return content, nil
}

func (s *Store) chatFolderNode(ctx context.Context, tx *ent.Tx, actor, conversation string, root *ent.File, relative string) (*ent.File, error) {
	if conversation == "" || root.LibraryKind != "folder" || Scope(root.Kind) != Space {
		return nil, fs.ErrNotExist
	}
	referenced, err := tx.ConversationFileReference.Query().Where(ref.NodeIDEQ(root.ID), ref.ConversationIDEQ(conversation),
		ref.HasConversationWith(conversationrow.AccountIDEQ(actor))).Exist(ctx)
	if err != nil {
		return nil, err
	}
	if !referenced {
		return nil, fs.ErrNotExist
	}
	if relative == "" {
		return root, nil
	}
	physical := path.Join(string(root.Path), relative)
	if !underPath(physical, string(root.Path)) {
		return nil, fs.ErrNotExist
	}
	node, err := s.chatFolderNodes(tx.Client(), actor, root.AccountID).Where(filePath(physical)).WithBlob().Only(ctx)
	return node, fileError(err)
}

func (s *Store) chatFolderNodes(client *ent.Client, actor, owner string) *ent.FileQuery {
	query := s.Scope(Space).nodes(client, owner)
	if actor != owner {
		query.Where(func(selector *sql.Selector) {
			selector.Where(shareableFilePathCondition(selector.C(file.FieldPath)))
		})
	}
	return query
}

func (s *Store) ListChatFolder(ctx context.Context, tx *ent.Tx, actor, conversation, name string) ([]Entry, error) {
	id, relative := libraryAttachmentPath(name)
	root, err := s.chatAttachmentNode(ctx, tx, actor, conversation, file.PublicIDEQ(id), false, true)
	if err != nil {
		return nil, err
	}
	if root.LibraryKind != "folder" {
		return nil, fs.ErrInvalid
	}
	folder, err := s.chatFolderNode(ctx, tx, actor, conversation, root, relative)
	if err != nil {
		return nil, err
	}
	if !fs.FileMode(folder.Mode).IsDir() {
		return nil, fs.ErrInvalid
	}
	const limit = 10000
	rows, err := s.chatFolderNodes(tx.Client(), actor, folder.AccountID).Where(s.Scope(Space).children(string(folder.Path) + "/")).
		Order(ent.Asc(file.FieldPath)).Limit(limit + 1).WithBlob().All(ctx)
	if err != nil {
		return nil, err
	}
	if len(rows) > limit {
		return nil, errors.New("directory entry limit exceeded")
	}
	result := make([]Entry, 0, len(rows))
	for _, row := range rows {
		entry := nodeEntry(row).Entry
		entry.Path = path.Join(name, path.Base(entry.Path))
		entry.Mode &^= 0222
		result = append(result, entry)
	}
	return result, nil
}

func (s *Store) searchChatFolder(ctx context.Context, actor, conversation, name, term, cursor string, limit int) (SearchPage, bool, error) {
	var page SearchPage
	var folderPath bool
	err := s.db.Read(ctx, func(tx *ent.Tx) error {
		id, relative := libraryAttachmentPath(name)
		root, err := s.chatAttachmentNode(ctx, tx, actor, conversation, file.PublicIDEQ(id), false, true)
		if err != nil || root.LibraryKind != "folder" {
			return err
		}
		folderPath = true
		folder, err := s.chatFolderNode(ctx, tx, actor, conversation, root, relative)
		if err != nil {
			return err
		}
		if !fs.FileMode(folder.Mode).IsDir() {
			return fs.ErrInvalid
		}
		var after int64
		if cursor != "" {
			after, err = strconv.ParseInt(cursor, 10, 64)
			if err != nil || after <= 0 {
				return fs.ErrInvalid
			}
		}
		physical := string(folder.Path)
		const batchSize = 100
		nodes := s.chatFolderNodes(tx.Client(), actor, folder.AccountID).Where(descendantPaths(physical + "/")).
			Order(ent.Asc(file.FieldID)).Limit(batchSize).WithBlob()
		for {
			rows, err := nodes.Clone().Where(file.IDGT(after)).All(ctx)
			if err != nil {
				return err
			}
			for _, row := range rows {
				if strings.Contains(strings.ToLower(path.Base(string(row.Path))), term) {
					if len(page.Hits) == limit {
						page.NextCursor = strconv.FormatInt(after, 10)
						return nil
					}
					entry := nodeEntry(row).Entry
					entry.Path = path.Join(name, strings.TrimPrefix(entry.Path, physical+"/"))
					entry.Mode &^= 0222
					page.Hits = append(page.Hits, SearchHit{Entry: entry})
				}
				after = row.ID
			}
			if len(rows) < batchSize {
				return nil
			}
		}
	})
	return page, folderPath, err
}
