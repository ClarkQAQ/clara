package blob

import (
	"context"
	"encoding/hex"
	"io/fs"
	"path"
	"strconv"
	"strings"
	"unicode/utf8"

	"clara/internal/db/ent"
	conversationrow "clara/internal/db/ent/conversation"
	"clara/internal/db/ent/file"
)

type ConversationFile struct {
	Entry
	Name, ConversationID, ConversationTitle string
	ConversationDeleted                     bool
}

func IsConversationFilePath(name string) bool {
	return ChatFileID(name) != ""
}

func IsConversationUploadPath(name string) bool {
	tail, ok := strings.CutPrefix(name, LibraryFileRoot+"/")
	if !ok || !utf8.ValidString(name) {
		return false
	}
	key, base, ok := strings.Cut(tail, "/")
	clean, err := Clean(name)
	if !ok || base == "" || strings.ContainsRune(base, '/') || err != nil || clean != name {
		return false
	}
	if len(key) != 36 || key[8] != '-' || key[13] != '-' || key[18] != '-' || key[23] != '-' || key != strings.ToLower(key) {
		return false
	}
	decoded, err := hex.DecodeString(key[:8] + key[9:13] + key[14:18] + key[19:23] + key[24:])
	return err == nil && len(decoded) == 16
}

func IsConversationFileDirectory(name string) bool {
	return name == LibraryFileRoot || IsConversationFilePath(name+"/file")
}

func parseConversationFileCursor(cursor string) (int64, int64, error) {
	if cursor == "" {
		return 0, 0, nil
	}
	stamp, id, ok := strings.Cut(cursor, ":")
	modified, timeErr := strconv.ParseInt(stamp, 10, 64)
	entryID, idErr := strconv.ParseInt(id, 10, 64)
	if !ok || timeErr != nil || idErr != nil || entryID <= 0 {
		return 0, 0, fs.ErrInvalid
	}
	return modified, entryID, nil
}

func (s *Store) ListConversationFiles(ctx context.Context, account, term, cursor string, limit int) ([]ConversationFile, string, error) {
	term = strings.ToLower(strings.TrimSpace(term))
	if len(term) > s.Limits().SearchBytes || len(cursor) > 64 || limit < 1 || limit > 100 {
		return nil, "", fs.ErrInvalid
	}
	modified, after, err := parseConversationFileCursor(cursor)
	if err != nil {
		return nil, "", err
	}
	var files []ConversationFile
	next := ""
	err = s.db.Read(ctx, func(tx *ent.Tx) error {
		query := tx.File.Query().Where(file.AccountIDEQ(account), file.OriginConversationIDNEQ(""), file.NamespaceEQ(string(Space)), file.LibraryHiddenEQ(false))
		var err error
		files, next, err = scanConversationFiles(ctx, tx, query, account, term, modified, after, limit)
		return err
	})
	return files, next, err
}

// SearchConversationWorkspaceFiles searches visible attachment names and shared folder contents.
func (s *Store) SearchConversationWorkspaceFiles(ctx context.Context, account, conversation, name, term, cursor string, limit int) (SearchPage, error) {
	var page SearchPage
	term = strings.ToLower(strings.TrimSpace(term))
	if term == "" || len(term) > s.Limits().SearchBytes || !utf8.ValidString(term) || len(cursor) > 64 || limit < 1 || limit > 100 {
		return page, fs.ErrInvalid
	}
	if IsLibraryAttachmentPath(name) {
		folderPage, folderPath, err := s.searchChatFolder(ctx, account, conversation, name, term, cursor, limit)
		if folderPath || err != nil {
			return folderPage, err
		}
	}
	offset := 0
	if cursor != "" {
		var err error
		offset, err = strconv.Atoi(cursor)
		if err != nil || offset < 0 {
			return page, fs.ErrInvalid
		}
	}
	err := s.db.Read(ctx, func(tx *ent.Tx) error {
		files, err := s.ConversationWorkspaceFiles(ctx, tx, account, conversation, name)
		if err != nil {
			return err
		}
		for i := offset; i < len(files); i++ {
			if !strings.Contains(strings.ToLower(path.Base(files[i].Path)), term) {
				continue
			}
			if len(page.Hits) >= limit {
				page.NextCursor = strconv.Itoa(i)
				break
			}
			page.Hits = append(page.Hits, SearchHit{Entry: files[i].Entry})
		}
		return nil
	})
	return page, err
}

func scanConversationFiles(ctx context.Context, tx *ent.Tx, query *ent.FileQuery, account, term string, modified, after int64, limit int) ([]ConversationFile, string, error) {
	const scanSize = 100
	query = query.WithBlob().Order(ent.Desc(file.FieldModifiedAt), ent.Desc(file.FieldID)).Limit(scanSize)
	var files []ConversationFile
	var next string
	for {
		batch := query.Clone()
		if after != 0 {
			batch.Where(file.Or(file.ModifiedAtLT(modified), file.And(file.ModifiedAtEQ(modified), file.IDLT(after))))
		}
		rows, err := batch.All(ctx)
		if err != nil {
			return nil, "", err
		}
		if len(rows) == 0 {
			return files, "", nil
		}
		conversationIDs := make([]string, 0, len(rows))
		for _, row := range rows {
			conversationIDs = append(conversationIDs, row.OriginConversationID)
		}
		conversations, err := tx.Conversation.Query().Where(conversationrow.AccountIDEQ(account),
			conversationrow.IDIn(conversationIDs...)).Select(conversationrow.FieldID, conversationrow.FieldTitle).All(ctx)
		if err != nil {
			return nil, "", err
		}
		titles := make(map[string]string, len(conversations))
		for _, conversation := range conversations {
			titles[conversation.ID] = conversation.Title
		}
		for _, row := range rows {
			title, exists := titles[row.OriginConversationID]
			if !exists {
				title = row.OriginConversationTitle
			}
			name := path.Base(string(row.Path))
			if !strings.Contains(strings.ToLower(name), term) && !strings.Contains(strings.ToLower(title), term) {
				continue
			}
			if len(files) == limit {
				return files, next, nil
			}
			origin := row.OriginConversationID
			entry := nodeEntry(row).Entry
			entry.Path = chatFile(row).Path
			files = append(files, ConversationFile{Entry: entry, Name: name,
				ConversationID: origin, ConversationTitle: title, ConversationDeleted: origin != "" && !exists})
			next = strconv.FormatInt(row.ModifiedAt, 10) + ":" + strconv.FormatInt(row.ID, 10)
		}
		if len(rows) < scanSize {
			return files, "", nil
		}
		last := rows[len(rows)-1]
		modified, after = last.ModifiedAt, last.ID
	}
}
