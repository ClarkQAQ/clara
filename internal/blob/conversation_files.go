package blob

import (
	"context"
	"encoding/hex"
	"errors"
	"io/fs"
	"path"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"clara/internal/db/ent"
	conversationrow "clara/internal/db/ent/conversation"
	"clara/internal/db/ent/file"
	"clara/internal/db/ent/predicate"
	"clara/internal/db/ent/submission"
	"clara/internal/db/ent/trashfile"
	"clara/internal/db/ent/trashitem"
	"entgo.io/ent/dialect/sql"
)

const (
	ConversationFileRoot            = "/mnt/conversation"
	ConversationBranchAttachmentKey = "@branch"
)

// LegacyConversationFileSource identifies recovered files without a verifiable chat.
const LegacyConversationFileSource = "legacy:unknown"

type ConversationFile struct {
	Entry
	Name, ConversationID, ConversationTitle string
	ConversationDeleted                     bool
}

func IsConversationFilePath(name string) bool {
	if ChatFileID(name) != "" {
		return true
	}
	if !strings.HasPrefix(name, ConversationFileRoot+"/") || !utf8.ValidString(name) {
		return false
	}
	clean, err := Clean(name)
	if err != nil || clean != name {
		return false
	}
	key, base, ok := strings.Cut(strings.TrimPrefix(name, ConversationFileRoot+"/"), "/")
	return ok && key != "" && base != "" && !strings.ContainsRune(base, '/')
}

func IsConversationUploadPath(name string) bool {
	if strings.HasPrefix(name, LibraryFileRoot+"/") {
		name = ConversationFileRoot + strings.TrimPrefix(name, LibraryFileRoot)
	}
	if !IsConversationFilePath(name) {
		return false
	}
	key, _, _ := strings.Cut(strings.TrimPrefix(name, ConversationFileRoot+"/"), "/")
	if len(key) != 36 || key[8] != '-' || key[13] != '-' || key[18] != '-' || key[23] != '-' || key != strings.ToLower(key) {
		return false
	}
	decoded, err := hex.DecodeString(key[:8] + key[9:13] + key[14:18] + key[19:23] + key[24:])
	return err == nil && len(decoded) == 16
}

func IsConversationFileDirectory(name string) bool {
	return name == LibraryFileRoot || name == ConversationFileRoot || IsConversationFilePath(name+"/file")
}

// ConversationWorkspaceFiles resolves readable attachment records for a file or virtual directory.
func (s *Store) ConversationWorkspaceFiles(ctx context.Context, tx *ent.Tx, account, conversation, name string) ([]DownloadContent, error) {
	if name == LibraryFileRoot || strings.HasPrefix(name, LibraryFileRoot+"/") {
		return s.chatWorkspaceNodes(ctx, tx, account, conversation, name)
	}
	query, err := s.conversationWorkspaceQuery(ctx, tx, account, conversation, name)
	if err != nil {
		return nil, err
	}
	const limit = 10000
	rows, err := query.WithBlob().Limit(limit + 1).All(ctx)
	if err != nil {
		return nil, err
	}
	if len(rows) > limit {
		return nil, errors.New("directory entry limit exceeded")
	}
	content := make([]DownloadContent, 0, len(rows))
	for _, row := range rows {
		entry := nodeEntry(row)
		if IsConversationFilePath(entry.Path) {
			content = append(content, DownloadContent{Entry: entry.Entry, Revision: *entry.digest, checksum: entry.checksum})
		}
	}
	return content, nil
}

func (s *Store) conversationWorkspaceQuery(ctx context.Context, tx *ent.Tx, account, conversation, name string) (*ent.FileQuery, error) {
	if conversation == "" || (!IsConversationFilePath(name) && !IsConversationFileDirectory(name)) {
		return nil, fs.ErrInvalid
	}
	own, err := tx.Conversation.Query().Where(conversationrow.IDEQ(conversation), conversationrow.AccountIDEQ(account)).Exist(ctx)
	if err != nil {
		return nil, err
	}
	if !own {
		return nil, fs.ErrNotExist
	}
	scope := s.Scope(ConversationFiles)
	filter := scope.children(name + "/")
	switch {
	case IsConversationFilePath(name):
		filter = filePath(name)
	case name == ConversationFileRoot:
		filter = descendantPaths(name + "/")
	}
	return scope.nodes(tx.Client(), account).Where(filter, file.DigestNotNil(), file.OriginConversationIDNEQ(""),
		file.Or(visibleConversationFile, file.AttachmentSubmissionKeyEQ(ConversationBranchAttachmentKey)),
		conversationWorkspaceOrigin(account, conversation)), nil
}

func conversationWorkspaceOrigin(account, current string) predicate.File {
	return func(selector *sql.Selector) {
		origin := sql.Table(conversationrow.Table)
		blocked := sql.Dialect(selector.Dialect()).Select(origin.C(conversationrow.FieldID)).From(origin).Where(sql.And(
			sql.ColumnsEQ(origin.C(conversationrow.FieldID), selector.C(file.FieldOriginConversationID)),
			sql.Or(sql.NEQ(origin.C(conversationrow.FieldAccountID), account), sql.And(
				sql.EQ(origin.C(conversationrow.FieldTemporary), true), sql.NEQ(origin.C(conversationrow.FieldID), current))),
		))
		selector.Where(sql.NotExists(blocked))
	}
}

func (s *Store) ConversationFileOrigin(ctx context.Context, tx *ent.Tx, account, name string) (string, error) {
	if !IsConversationFilePath(name) {
		return "", fs.ErrInvalid
	}
	entry, err := s.Scope(ConversationFiles).findFile(ctx, tx.Client(), account, name)
	return entry.originConversationID, err
}

func (s *Store) PublishedConversationFile(ctx context.Context, tx *ent.Tx, account, conversation, name string) (bool, error) {
	if !IsConversationFilePath(name) {
		return false, fs.ErrInvalid
	}
	return s.Scope(ConversationFiles).nodes(tx.Client(), account).Where(filePath(name), file.DigestNotNil(),
		file.OriginConversationIDEQ(conversation), visibleConversationFile).Exist(ctx)
}

// AttachConversationFile claims a staged upload or snapshots the source content.
// The caller holds the account lock and publishes its attachment in the same transaction.
func (s *Store) AttachConversationFile(ctx context.Context, tx *ent.Tx, account, conversation, title, sourcePath, targetPath string, sourceScope Scope, submissionKey ...string) error {
	return s.attachConversationFile(ctx, tx, account, conversation, title, sourcePath, targetPath, sourceScope, time.Now(), false, submissionKey...)
}

func (s *Store) BackfillConversationFile(ctx context.Context, tx *ent.Tx, account, conversation, title, sourcePath, targetPath string, sourceScope Scope, createdAt time.Time, submissionKey ...string) error {
	return s.attachConversationFile(ctx, tx, account, conversation, title, sourcePath, targetPath, sourceScope, createdAt, true, submissionKey...)
}

func (s *Store) attachConversationFile(ctx context.Context, tx *ent.Tx, account, conversation, title, sourcePath, targetPath string, sourceScope Scope, createdAt time.Time, backfill bool, submissionKey ...string) error {
	if conversation == "" || !IsConversationFilePath(targetPath) || len(submissionKey) > 1 {
		return fs.ErrInvalid
	}
	source := s.Scope(sourceScope)
	name, err := source.clean(sourcePath)
	if err != nil || name == "/" || name != sourcePath {
		return fs.ErrInvalid
	}
	client := tx.Client()
	entry, err := source.findFile(ctx, client, account, name)
	if err != nil {
		return err
	}
	if entry.digest == nil {
		return fs.ErrInvalid
	}
	var key string
	if len(submissionKey) != 0 {
		key = submissionKey[0]
	}
	if sourceScope == ConversationFiles && entry.originConversationID != "" && entry.originConversationID != conversation &&
		(!backfill || name == targetPath) {
		return fs.ErrNotExist
	}
	if sourceScope == ConversationFiles && name == targetPath {
		if entry.originConversationID != "" {
			if entry.attachmentSubmissionKey == key || entry.attachmentSubmissionKey == "" {
				return nil
			}
			previous, err := tx.Submission.Query().Where(submission.KeyEQ(entry.attachmentSubmissionKey),
				submission.ConversationIDEQ(conversation)).Only(ctx)
			if err != nil {
				return fileError(err)
			}
			if previous.Status == submission.StatusDelivered {
				return nil
			}
			if key == "" || (previous.Status != submission.StatusRemoved && previous.Status != submission.StatusQueued) {
				return fs.ErrExist
			}
		}
		return tx.File.UpdateOneID(entry.id).SetOriginConversationID(conversation).SetOriginConversationTitle(title).
			SetAttachmentSubmissionKey(key).SetModifiedAt(createdAt.UnixMilli()).Exec(ctx)
	}
	return s.snapshotConversationFile(ctx, tx, account, conversation, title, targetPath, entry, createdAt, key, backfill)
}

// SnapshotConversationFile copies a published version resolved by ConversationWorkspaceFiles in this transaction.
// The caller holds the account lock.
func (s *Store) SnapshotConversationFile(ctx context.Context, tx *ent.Tx, account, conversation, title, targetPath string, source DownloadContent) error {
	if conversation == "" || !IsConversationFilePath(source.Path) || !IsConversationFilePath(targetPath) || targetPath == source.Path {
		return fs.ErrInvalid
	}
	entry, err := s.Scope(ConversationFiles).findFile(ctx, tx.Client(), account, source.Path)
	if err != nil {
		return err
	}
	if entry.digest == nil || entry.ID != source.ID || *entry.digest != source.Revision {
		return ErrVersionConflict
	}
	return s.snapshotConversationFile(ctx, tx, account, conversation, title, targetPath, entry, time.Now(), "", false)
}

func (s *Store) snapshotConversationFile(ctx context.Context, tx *ent.Tx, account, conversation, title, targetPath string, entry fileEntry, createdAt time.Time, submissionKey string, backfill bool) error {
	scope := s.Scope(ConversationFiles)
	client := tx.Client()
	if err := scope.checkMissing(ctx, client, account, targetPath); err != nil {
		return err
	}
	if !backfill {
		if err := s.checkQuota(ctx, client, account, entry.Size, time.Now().UnixMilli()); err != nil {
			return err
		}
	}
	entry.Path = targetPath
	entry.Modified = createdAt
	entry.Meta = nil
	entry.MetaRevision = 0
	entry.header = ""
	entry.originConversationID = conversation
	entry.originConversationTitle = title
	entry.attachmentSubmissionKey = submissionKey
	return scope.createFiles(ctx, tx, account, []fileEntry{entry})
}

// WriteConversationFile stores generated content together with its publishing operation.
func (s *Store) WriteConversationFile(ctx context.Context, account, conversation, title, targetPath string, body []byte, after func(*ent.Tx) error) error {
	if conversation == "" || !IsConversationFilePath(targetPath) || int64(len(body)) > s.MaxFileBytes() {
		return fs.ErrInvalid
	}
	scope := s.Scope(ConversationFiles)
	return s.writeUploads(ctx, account, func(tx *ent.Tx, uploads *[]string) error {
		client := tx.Client()
		if err := scope.checkMissing(ctx, client, account, targetPath); err != nil {
			return err
		}
		now := time.Now()
		if err := s.checkQuota(ctx, client, account, int64(len(body)), now.UnixMilli()); err != nil {
			return err
		}
		digest, err := s.putBlob(ctx, tx, body, now.UnixMilli(), uploads)
		if err != nil {
			return err
		}
		entry := fileEntry{
			Entry: Entry{Path: targetPath, Mode: 0600, Modified: now}, digest: &digest,
			originConversationID: conversation, originConversationTitle: title,
		}
		if err := scope.createFiles(ctx, tx, account, []fileEntry{entry}); err != nil {
			return err
		}
		if after != nil {
			return after(tx)
		}
		return nil
	})
}

func visibleConversationFile(selector *sql.Selector) {
	submissions := sql.Table(submission.Table)
	delivered := sql.Dialect(selector.Dialect()).Select(submissions.C(submission.FieldKey)).From(submissions).Where(sql.And(
		sql.ColumnsEQ(submissions.C(submission.FieldKey), selector.C(file.FieldAttachmentSubmissionKey)),
		sql.EQ(submissions.C(submission.FieldStatus), string(submission.StatusDelivered)),
	))
	selector.Where(sql.Or(sql.EQ(selector.C(file.FieldAttachmentSubmissionKey), ""), sql.Exists(delivered)))
}

func temporaryConversationFile(selector *sql.Selector) {
	conversations := sql.Table(conversationrow.Table)
	temporary := sql.Dialect(selector.Dialect()).Select(conversations.C(conversationrow.FieldID)).From(conversations).Where(sql.And(
		sql.ColumnsEQ(conversations.C(conversationrow.FieldID), selector.C(file.FieldOriginConversationID)),
		sql.EQ(conversations.C(conversationrow.FieldTemporary), true),
	))
	selector.Where(sql.NotExists(temporary))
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
	if len(term) > 512 || len(cursor) > 64 || limit < 1 || limit > 100 {
		return nil, "", fs.ErrInvalid
	}
	modified, after, err := parseConversationFileCursor(cursor)
	if err != nil {
		return nil, "", err
	}
	var files []ConversationFile
	next := ""
	err = s.db.Read(ctx, func(tx *ent.Tx) error {
		query := tx.File.Query().Where(file.AccountIDEQ(account), file.OriginConversationIDNEQ(""), file.Or(file.And(file.KindEQ(string(Space)), file.LibraryHiddenEQ(false)), file.And(file.KindEQ(string(ConversationFiles)), visibleConversationFile, temporaryConversationFile)))
		var err error
		files, next, err = scanConversationFiles(ctx, tx, query, account, term, modified, after, limit)
		return err
	})
	return files, next, err
}

// SearchConversationWorkspaceFiles matches a file name or source conversation title.
func (s *Store) SearchConversationWorkspaceFiles(ctx context.Context, account, conversation, name, term, cursor string, limit int) (SearchPage, error) {
	var page SearchPage
	term = strings.ToLower(strings.TrimSpace(term))
	if term == "" || len(term) > 512 || !utf8.ValidString(term) || len(cursor) > 64 || limit < 1 || limit > 100 {
		return page, fs.ErrInvalid
	}
	if IsLibraryAttachmentPath(name) {
		folderPage, folderPath, err := s.searchChatFolder(ctx, account, conversation, name, term, cursor, limit)
		if folderPath || err != nil {
			return folderPage, err
		}
	}
	if name == LibraryFileRoot || strings.HasPrefix(name, LibraryFileRoot+"/") {
		offset := 0
		if cursor != "" {
			var err error
			offset, err = strconv.Atoi(cursor)
			if err != nil || offset < 0 {
				return page, fs.ErrInvalid
			}
		}
		err := s.db.Read(ctx, func(tx *ent.Tx) error {
			files, err := s.chatWorkspaceNodes(ctx, tx, account, conversation, name)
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
	modified, after, err := parseConversationFileCursor(cursor)
	if err != nil {
		return page, err
	}
	err = s.db.Read(ctx, func(tx *ent.Tx) error {
		query, err := s.conversationWorkspaceQuery(ctx, tx, account, conversation, name)
		if err != nil {
			return err
		}
		if name != ConversationFileRoot {
			exists, err := query.Clone().Exist(ctx)
			if err != nil {
				return err
			}
			if !exists {
				return fs.ErrNotExist
			}
		}
		files, next, err := scanConversationFiles(ctx, tx, query, account, term, modified, after, limit)
		if err != nil {
			return err
		}
		for _, file := range files {
			entry := file.Entry
			entry.Meta = map[string]any{"title": file.ConversationTitle}
			page.Hits = append(page.Hits, SearchHit{Entry: entry})
		}
		page.NextCursor = next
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
			if origin == LegacyConversationFileSource {
				origin = ""
			}
			entry := nodeEntry(row).Entry
			if row.LibraryKind != "" {
				entry.Path = chatFile(row).Path
			}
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

// DeleteConversationFiles runs under the caller's account and conversation locks.
func (s *Store) DeleteConversationFiles(ctx context.Context, tx *ent.Tx, account, conversation, title string, remove bool) error {
	scope := s.Scope(ConversationFiles)
	now := time.Now()
	query := scope.nodes(tx.Client(), account).Where(file.OriginConversationIDEQ(conversation))
	entries, err := query.Clone().WithBlob().All(ctx)
	if err != nil {
		return err
	}
	deliveredIDs, err := query.Where(visibleConversationFile).IDs(ctx)
	if err != nil {
		return err
	}
	delivered := make(map[int64]bool, len(deliveredIDs))
	for _, id := range deliveredIDs {
		delivered[id] = true
	}
	if err := tx.TrashFile.Update().Where(trashfile.OriginConversationIDEQ(conversation),
		trashfile.HasItemWith(trashitem.AccountIDEQ(account), trashitem.KindEQ(string(ConversationFiles)))).
		SetOriginConversationTitle(title).Exec(ctx); err != nil {
		return err
	}
	var released []fileEntry
	for _, row := range entries {
		entry := nodeEntry(row)
		entry.originConversationTitle = title
		if delivered[row.ID] && !remove {
			if err := tx.File.UpdateOneID(row.ID).SetOriginConversationTitle(title).SetAttachmentSubmissionKey("").Exec(ctx); err != nil {
				return err
			}
			continue
		}
		if delivered[row.ID] {
			if err := scope.trashTree(ctx, tx, account, entry.Entry, []fileEntry{entry}, now); err != nil {
				return err
			}
		} else {
			released = append(released, entry)
		}
		if err := scope.deleteTree(ctx, tx, account, entry.Path); err != nil {
			return err
		}
	}
	return scope.releaseBlobs(ctx, tx, fileDigests(released), now.UnixMilli())
}

func (s *Store) DiscardTemporaryConversationFiles(ctx context.Context, tx *ent.Tx, account, conversation string) error {
	scope := s.Scope(ConversationFiles)
	query := scope.nodes(tx.Client(), account).Where(file.OriginConversationIDEQ(conversation))
	entries, err := query.WithBlob().All(ctx)
	if err != nil {
		return err
	}
	var removed []fileEntry
	for _, row := range entries {
		entry := nodeEntry(row)
		if err := scope.deleteTree(ctx, tx, account, entry.Path); err != nil {
			return err
		}
		removed = append(removed, entry)
	}
	return scope.releaseBlobs(ctx, tx, fileDigests(removed), time.Now().UnixMilli())
}

func (s *Store) RemoveStagedConversationFile(ctx context.Context, account, name string) error {
	if !IsConversationFilePath(name) {
		return fs.ErrInvalid
	}
	scope := s.Scope(ConversationFiles)
	return s.writeAccount(ctx, account, true, func(tx *ent.Tx) error {
		entry, err := scope.findFile(ctx, tx.Client(), account, name)
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		if err != nil {
			return err
		}
		if entry.originConversationID != "" {
			return fs.ErrPermission
		}
		if err := scope.deleteTree(ctx, tx, account, name); err != nil {
			return err
		}
		return scope.releaseBlobs(ctx, tx, fileDigests([]fileEntry{entry}), time.Now().UnixMilli())
	})
}
