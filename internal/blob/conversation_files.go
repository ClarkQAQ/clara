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

	"clara-cloud/ent"
	conversationrow "clara-cloud/ent/conversation"
	"clara-cloud/ent/file"
	"clara-cloud/ent/submission"
	"clara-cloud/ent/trashfile"
	"clara-cloud/ent/trashitem"
	"entgo.io/ent/dialect/sql"
)

const ConversationFileRoot = "/mnt/conversation"

// LegacyConversationFileSource identifies recovered files without a verifiable chat.
const LegacyConversationFileSource = "legacy:unknown"

type ConversationFile struct {
	Entry
	Name, ConversationID, ConversationTitle string
	ConversationDeleted                     bool
}

func IsConversationFilePath(name string) bool {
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
	scope := s.Scope(ConversationFiles)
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
	entry.text = ""
	entry.originConversationID = conversation
	entry.originConversationTitle = title
	entry.attachmentSubmissionKey = key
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
	scope := s.Scope(ConversationFiles)
	var files []ConversationFile
	next := ""
	err = s.db.Read(ctx, func(tx *ent.Tx) error {
		const scanSize = 100
		for {
			query := scope.nodes(tx.Client(), account).Where(file.OriginConversationIDNEQ(""),
				visibleConversationFile, temporaryConversationFile).WithBlob().
				Order(ent.Desc(file.FieldModifiedAt), ent.Desc(file.FieldID)).Limit(scanSize)
			if after != 0 {
				query.Where(file.Or(file.ModifiedAtLT(modified), file.And(file.ModifiedAtEQ(modified), file.IDLT(after))))
			}
			rows, err := query.All(ctx)
			if err != nil {
				return err
			}
			if len(rows) == 0 {
				next = ""
				return nil
			}
			conversationIDs := make([]string, 0, len(rows))
			for _, row := range rows {
				conversationIDs = append(conversationIDs, row.OriginConversationID)
			}
			conversations, err := tx.Conversation.Query().Where(conversationrow.AccountIDEQ(account),
				conversationrow.IDIn(conversationIDs...)).Select(conversationrow.FieldID, conversationrow.FieldTitle).All(ctx)
			if err != nil {
				return err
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
				if strings.Contains(strings.ToLower(name), term) || strings.Contains(strings.ToLower(title), term) {
					if len(files) == limit {
						return nil
					}
					origin := row.OriginConversationID
					if origin == LegacyConversationFileSource {
						origin = ""
					}
					files = append(files, ConversationFile{Entry: nodeEntry(row).Entry, Name: name,
						ConversationID: origin, ConversationTitle: title, ConversationDeleted: origin != "" && !exists})
					next = strconv.FormatInt(row.ModifiedAt, 10) + ":" + strconv.FormatInt(row.ID, 10)
				}
			}
			if len(rows) < scanSize {
				next = ""
				return nil
			}
			last := rows[len(rows)-1]
			modified, after = last.ModifiedAt, last.ID
		}
	})
	return files, next, err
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
