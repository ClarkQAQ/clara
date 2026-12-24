package blob

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"path"
	"strings"
	"time"

	ent "clara/ent/cloud"
	"clara/ent/cloud/chatfileupload"
	"clara/ent/cloud/conversation"
	ref "clara/ent/cloud/conversationfilereference"
	"clara/ent/cloud/file"
	"clara/ent/cloud/predicate"

	"entgo.io/ent/dialect"
	entsql "entgo.io/ent/dialect/sql"
)

// LibraryFileRoot exposes stable file handles to conversations and the Agent filesystem.
const LibraryFileRoot = "/files"

const (
	chatOutputPrefix  = "outputs:"
	pendingChatOutput = "pending_output"
)

// ChatOutputs holds only unpublished deliverables. A send moves the same
// node into Space, leaving ordinary project files and their paths untouched.
func ChatOutputs(conversation string) Scope {
	return Scope(chatOutputPrefix + conversation)
}

func (scope Scope) isChatOutput() bool {
	return strings.HasPrefix(string(scope), chatOutputPrefix)
}

func chatOutputSource(temporary bool) string {
	if temporary {
		return pendingChatOutput
	}
	return "generated"
}

type ChatFile struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Path      string `json:"path"`
	Directory bool   `json:"directory,omitempty"`
}

func chatFile(row *ent.File) ChatFile {
	id := row.PublicID
	name := row.LibraryName
	if name == "" || strings.ContainsRune(name, '/') {
		name = path.Base(string(row.Path))
	}
	return ChatFile{ID: id, Name: name, Path: LibraryFileRoot + "/" + id + "/" + name, Directory: row.MediaClass == "folder"}
}

func ChatFileID(name string) string {
	id, relative := libraryAttachmentPath(name)
	if relative != "" || strings.HasSuffix(name, "/") {
		return ""
	}
	return id
}

// The account lock serializes allocation even when an upload and its retry overlap.
func uniqueChatName(ctx context.Context, tx *ent.Tx, account, folder string, parentID int64, name string, exclude int64) (string, error) {
	if name == "" || name == "." || name == ".." || strings.ContainsAny(name, "/\\\x00") {
		return "", fs.ErrInvalid
	}
	ext := path.Ext(name)
	if ext == name {
		ext = ""
	}
	for i := 0; ; i++ {
		label := name
		if i > 0 {
			label = fmt.Sprintf("%s (%d)%s", strings.TrimSuffix(name, ext), i, ext)
		}
		candidate := path.Join(folder, label)
		if _, err := Clean(candidate); err != nil {
			return "", err
		}
		// A manifest at its reserved path would turn the entire destination into a skill.
		if folder != "/" && skillManifestPath(candidate) {
			continue
		}
		used, err := tx.File.Query().Where(file.AccountIDEQ(account), file.IDNEQ(exclude), file.Or(
			file.And(file.NamespaceEQ(string(Space)), filePath(candidate)),
			file.And(file.LibraryParentIDEQ(parentID), file.MediaClassNEQ(""), file.LibraryNameEQ(label)),
		)).Exist(ctx)
		if err != nil || !used {
			return candidate, err
		}
	}
}

func (s *Store) UploadedChatFile(ctx context.Context, account, key string) (ChatFile, error) {
	item, err := s.db.ChatFileUpload.Query().Where(chatfileupload.AccountIDEQ(account), chatfileupload.UploadKeyEQ(key)).Only(ctx)
	if err != nil {
		return ChatFile{}, fileError(err)
	}
	row, err := s.db.File.Get(ctx, item.NodeID)
	if err != nil {
		return ChatFile{}, fileError(err)
	}
	return chatFile(row), nil
}

func (s *Store) CreateChatUpload(ctx context.Context, account, key, name string, body io.Reader) (ChatFile, string, error) {
	var result ChatFile
	if key == "" || len(key) > 128 {
		return result, "", fs.ErrInvalid
	}
	staged, err := stageContent(ctx, body, s.MaxUploadBytes(), s.storage)
	if err != nil {
		return result, "", err
	}
	defer staged.Close()
	if err := s.checkSize(staged.kind, staged.Size); err != nil {
		return result, "", err
	}
	input := staged.source()
	s.prepareImage(ctx, &input)
	var revision string
	err = s.writeUploads(ctx, account, func(tx *ent.Tx, uploads *[]string) error {
		existing, err := tx.ChatFileUpload.Query().Where(chatfileupload.AccountIDEQ(account), chatfileupload.UploadKeyEQ(key)).Only(ctx)
		if err != nil && !ent.IsNotFound(err) {
			return err
		}
		var row *ent.File
		var location string
		if existing != nil {
			row, err = tx.File.Get(ctx, existing.NodeID)
			if err != nil {
				return fileError(err)
			}
			location = string(row.Path)
		} else {
			location, err = s.chatLocation(ctx, tx, account, name, 0)
			if err != nil {
				return err
			}
		}
		source, normalized, err := s.normalizeSource(ctx, location, input)
		if err != nil {
			return err
		}
		if normalized != nil {
			defer normalized.Close()
			if err := s.checkSize(source.kind, source.Size); err != nil {
				return err
			}
		}
		if row != nil {
			if row.Digest == nil || row.OriginConversationID == "" && *row.Digest != source.SHA512 {
				return ErrVersionConflict
			}
			result, revision = chatFile(row), *row.Digest
			setUploadRevision(ctx, revision)
			return nil
		}
		text, err := contentHeader(source, nil)
		if err != nil {
			return err
		}
		now := time.Now()
		if err := s.checkQuota(ctx, tx.Client(), account, source.Size, now.UnixMilli()); err != nil {
			return err
		}
		revision, err = s.putBlobSource(ctx, tx, source, now.UnixMilli(), uploads)
		if err != nil {
			return err
		}
		setUploadRevision(ctx, revision)
		entry := fileEntry{Entry: Entry{Path: location, Mode: 0600, Modified: now}, digest: &revision, header: text, hidden: true}
		if err := s.Scope(Space).createFiles(ctx, tx, account, []fileEntry{entry}); err != nil {
			return err
		}
		row, err = tx.File.Query().Where(file.AccountIDEQ(account), file.NamespaceEQ(string(Space)), filePath(location)).Only(ctx)
		if err != nil {
			return err
		}
		result = chatFile(row)
		return tx.ChatFileUpload.Create().SetAccountID(account).SetUploadKey(key).SetNodeID(row.ID).Exec(ctx)
	})
	return result, revision, err
}

func (s *Store) chatAttachmentNode(ctx context.Context, tx *ent.Tx, actor, chat string, match predicate.File, writing, allowFolder bool) (*ent.File, error) {
	readable := file.Or(file.DigestNotNil(), file.MediaClassEQ("skill"))
	if allowFolder {
		readable = file.Or(readable, file.And(file.NamespaceEQ(string(Space)), file.MediaClassEQ("folder"), file.LibraryHiddenEQ(false)))
	}
	query := tx.File.Query().Where(match, readable).WithBlob()
	if writing && s.db.Dialect() == dialect.Postgres {
		query.ForUpdate()
	}
	row, err := query.Only(ctx)
	if err != nil {
		return nil, fileError(err)
	}
	if Scope(row.Namespace) == Memory {
		// Older chats reference the virtual file directly. New sends use a snapshot.
		if writing || row.AccountID != actor {
			return nil, fs.ErrNotExist
		}
		references := tx.ConversationFileReference.Query().Where(ref.NodeIDEQ(row.ID), ref.HasConversationWith(conversation.AccountIDEQ(actor)))
		if chat != "" {
			references.Where(ref.ConversationIDEQ(chat))
		}
		exists, err := references.Exist(ctx)
		if err != nil {
			return nil, err
		}
		if !exists {
			return nil, fs.ErrNotExist
		}
		return row, nil
	}
	if row.LibraryHidden {
		if Scope(row.Namespace).isChatOutput() && (!writing || Scope(row.Namespace) != ChatOutputs(chat)) {
			return nil, fs.ErrNotExist
		}
		if row.AccountID != actor || (chat != "" && row.OriginConversationID != chat && (!writing || row.OriginConversationID != "")) {
			return nil, fs.ErrNotExist
		}
		return row, nil
	}
	_, err = s.LibraryEntryTx(ctx, tx, actor, row.PublicID)
	if err != nil {
		return nil, err
	}
	return row, nil
}

func (s *Store) ReferenceChatFile(ctx context.Context, tx *ent.Tx, chat *ent.Conversation, scope Scope, source, submission string) (ChatFile, error) {
	return s.referenceChatFile(ctx, tx, chat, scope, source, submission, false)
}

func (s *Store) ReferenceChatInput(ctx context.Context, tx *ent.Tx, chat *ent.Conversation, source, submission string) (ChatFile, error) {
	return s.referenceChatFile(ctx, tx, chat, Space, source, submission, true)
}

func (s *Store) referenceChatFile(ctx context.Context, tx *ent.Tx, chat *ent.Conversation, scope Scope, source, submission string, allowFolder bool) (ChatFile, error) {
	publicID := ChatFileID(source)
	allowFolder = allowFolder && publicID != ""
	match := file.PublicIDEQ(publicID)
	if publicID == "" {
		sourceStore := s.Scope(scope)
		if scope == Space {
			sourceStore = s.ChatWorkspace(chat.ID)
		}
		node, err := sourceStore.findFile(ctx, tx.Client(), chat.AccountID, source)
		if err != nil {
			return ChatFile{}, err
		}
		id := node.id
		if scope == Space && path.Dir(source) != "/" && path.Base(source) == "SKILL.md" {
			parent, err := s.Scope(scope).findFile(ctx, tx.Client(), chat.AccountID, path.Dir(source))
			if err != nil {
				return ChatFile{}, err
			}
			if parent.libraryKind == "skill" {
				id = parent.id
			}
		} else if scope.virtualTextFile() {
			// These settings are outside the library. Publish the selected content as a generated file.
			if node.digest == nil {
				return ChatFile{}, fs.ErrNotExist
			}
			location, err := s.chatLocation(ctx, tx, chat.AccountID, path.Base(source), 0)
			if err != nil {
				return ChatFile{}, err
			}
			if err = s.checkQuota(ctx, tx.Client(), chat.AccountID, node.Size, time.Now().UnixMilli()); err != nil {
				return ChatFile{}, err
			}
			node.Path, node.Modified, node.Meta = location, time.Now(), map[string]any{"source": "generated"}
			node.originConversationID, node.originConversationTitle, node.hidden = chat.ID, chat.Title, chat.Temporary
			node.librarySource = chatOutputSource(chat.Temporary)
			if err = s.Scope(Space).createFiles(ctx, tx, chat.AccountID, []fileEntry{node}); err != nil {
				return ChatFile{}, err
			}
			id, err = tx.File.Query().Where(file.AccountIDEQ(chat.AccountID), file.NamespaceEQ(string(Space)), filePath(location)).OnlyID(ctx)
			if err != nil {
				return ChatFile{}, err
			}
		}
		match = file.IDEQ(id)
	}
	row, err := s.chatAttachmentNode(ctx, tx, chat.AccountID, chat.ID, match, true, allowFolder)
	if err != nil {
		return ChatFile{}, err
	}
	if row.LibraryHidden && row.OriginConversationID == "" {
		previous := string(row.Path)
		location, err := s.chatLocation(ctx, tx, chat.AccountID, path.Base(previous), row.ID)
		if err != nil {
			return ChatFile{}, err
		}
		update := tx.File.UpdateOneID(row.ID).SetOriginConversationID(chat.ID).SetOriginConversationTitle(chat.Title).
			SetLibraryHidden(chat.Temporary).SetPath([]byte(location))
		if Scope(row.Namespace) == ChatOutputs(chat.ID) {
			update.SetNamespace(string(Space)).SetLibrarySource(chatOutputSource(chat.Temporary))
		} else if Scope(row.Namespace) != Space {
			return ChatFile{}, fs.ErrNotExist
		}
		row, err = update.Save(ctx)
		if err != nil {
			return ChatFile{}, err
		}
		if err := s.updateNodeIndex(ctx, tx, row, location != previous); err != nil {
			return ChatFile{}, err
		}
		if !chat.Temporary {
			if err := s.recordChange(ctx, tx, chat.AccountID, "create", row, "", true); err != nil {
				return ChatFile{}, err
			}
		}
	}
	err = tx.ConversationFileReference.Create().SetNodeID(row.ID).SetConversationID(chat.ID).SetSubmissionKey(submission).
		OnConflictColumns(ref.FieldConversationID, ref.FieldNodeID, ref.FieldSubmissionKey).DoNothing().Exec(ctx)
	if errors.Is(err, sql.ErrNoRows) {
		err = nil
	}
	return chatFile(row), err
}

func (s *Store) ChatFileContentTx(ctx context.Context, tx *ent.Tx, account, conversation, name string) (DownloadContent, error) {
	row, err := s.chatAttachmentNode(ctx, tx, account, conversation, file.PublicIDEQ(ChatFileID(name)), false, false)
	if err != nil {
		return DownloadContent{}, err
	}
	return chatFileContent(ctx, tx, row)
}

func chatFileContent(ctx context.Context, tx *ent.Tx, row *ent.File) (DownloadContent, error) {
	item := chatFile(row)
	if row.MediaClass == "skill" {
		skill, err := tx.File.Query().Where(file.AccountIDEQ(row.AccountID), file.NamespaceEQ(row.Namespace), filePath(path.Join(string(row.Path), "SKILL.md")), file.DigestNotNil()).WithBlob().Only(ctx)
		if err != nil {
			return DownloadContent{}, fileError(err)
		}
		row = skill
	}
	entry := nodeEntry(row)
	entry.ID, entry.Path = item.ID, item.Path
	return entry.downloadContent(), nil
}

func (s *Store) ChatFileContent(ctx context.Context, account, name string) (DownloadContent, error) {
	var content DownloadContent
	err := s.db.Read(ctx, func(tx *ent.Tx) error {
		var err error
		content, err = s.ChatFileContentTx(ctx, tx, account, "", name)
		return err
	})
	return content, err
}

func (s *Store) ChatFileConversations(ctx context.Context, account, id string) ([]*ent.Conversation, error) {
	if !ValidFileID(id) {
		return nil, fs.ErrInvalid
	}
	var result []*ent.Conversation
	err := s.db.Read(ctx, func(tx *ent.Tx) error {
		node, err := s.chatAttachmentNode(ctx, tx, account, "", file.And(file.PublicIDEQ(id), file.NamespaceNEQ(string(Memory))), false, false)
		if err != nil {
			return err
		}
		result, err = tx.Conversation.Query().Where(conversation.AccountIDEQ(account), conversation.TemporaryEQ(false), func(sel *entsql.Selector) {
			d := entsql.Dialect(sel.Dialect())
			r := d.Table(ref.Table)
			used := d.Select(r.C(ref.FieldConversationID)).From(r).Where(entsql.EQ(r.C(ref.FieldNodeID), node.ID))
			sel.Where(entsql.In(sel.C(conversation.FieldID), used))
		}).Order(ent.Desc(conversation.FieldUpdatedAt), ent.Desc(conversation.FieldID)).All(ctx)
		return err
	})
	return result, err
}

func (s *Store) DiscardChatUpload(ctx context.Context, account, name string) error {
	id := ChatFileID(name)
	if id == "" {
		return fs.ErrInvalid
	}
	return s.writeAccount(ctx, account, true, func(tx *ent.Tx) error {
		row, err := tx.File.Query().Where(file.PublicIDEQ(id), file.AccountIDEQ(account), file.LibraryHiddenEQ(true), file.OriginConversationIDEQ("")).WithBlob().Only(ctx)
		if ent.IsNotFound(err) {
			return nil
		}
		if err != nil {
			return err
		}
		return s.purgeChatNode(ctx, tx, row.ID, row.Digest)
	})
}

func (s *ScopedStore) purgeChatNode(ctx context.Context, tx *ent.Tx, id int64, digest *string) error {
	if _, err := tx.ConversationFileReference.Delete().Where(ref.NodeIDEQ(id)).Exec(ctx); err != nil {
		return err
	}
	if _, err := tx.ChatFileUpload.Delete().Where(chatfileupload.NodeIDEQ(id)).Exec(ctx); err != nil {
		return err
	}
	if err := tx.File.DeleteOneID(id).Exec(ctx); err != nil {
		return err
	}
	if digest == nil {
		return nil
	}
	return s.releaseBlobs(ctx, tx, []string{*digest}, time.Now().UnixMilli())
}

// Release only nodes created by chat uploads or generation. Previously existing library files stay in place.
func (s *Store) ReleaseChatFiles(ctx context.Context, tx *ent.Tx, account, chat string, remove bool) error {
	if err := DiscardChatOutputs(ctx, tx, account, chat); err != nil {
		return err
	}
	query := tx.File.Query().Where(file.AccountIDEQ(account), file.OriginConversationIDNEQ(""), file.Or(file.And(file.OriginConversationIDEQ(chat), file.LibraryHiddenEQ(true)), func(sel *entsql.Selector) {
		d := entsql.Dialect(sel.Dialect())
		r := d.Table(ref.Table)
		refs := d.Select(r.C(ref.FieldNodeID)).From(r).Where(entsql.EQ(r.C(ref.FieldConversationID), chat))
		sel.Where(entsql.In(sel.C(file.FieldID), refs))
	})).Order(ent.Asc(file.FieldID)).WithBlob()
	if s.db.Dialect() == dialect.Postgres {
		query.ForUpdate()
	}
	nodes, err := query.All(ctx)
	if err != nil {
		return err
	}
	if _, err = tx.ConversationFileReference.Delete().Where(ref.ConversationIDEQ(chat)).Exec(ctx); err != nil {
		return err
	}
	for _, row := range nodes {
		if !remove {
			continue
		}
		used, err := tx.ConversationFileReference.Query().Where(ref.NodeIDEQ(row.ID)).Exist(ctx)
		if err != nil {
			return err
		}
		if used {
			continue
		}
		if row.LibraryHidden {
			if err := s.purgeChatNode(ctx, tx, row.ID, row.Digest); err != nil {
				return err
			}
			continue
		}
		entry := nodeEntry(row)
		if err := s.Scope(Space).trashTree(ctx, tx, account, entry.Entry, []fileEntry{entry}, time.Now()); err != nil {
			return err
		}
		if err := s.Scope(Space).deleteTree(ctx, tx, account, entry.Path); err != nil {
			return err
		}
	}
	return nil
}

func (s *Store) CreateChatOutput(ctx context.Context, account, conversation, name string, body []byte, after func(*ent.Tx, ChatFile) error) (ChatFile, error) {
	var result ChatFile
	source, err := sourceFromBytes(ctx, body)
	if err != nil {
		return result, err
	}
	if err := s.checkSize(source.kind, source.Size); err != nil {
		return result, err
	}
	s.prepareImage(ctx, &source)
	err = s.writeUploads(ctx, account, func(tx *ent.Tx, uploads *[]string) error {
		chat, err := tx.Conversation.Get(ctx, conversation)
		if err != nil {
			return err
		}
		if chat.AccountID != account {
			return fs.ErrNotExist
		}
		location, err := s.chatLocation(ctx, tx, account, name, 0)
		if err != nil {
			return err
		}
		source, staged, err := s.normalizeSource(ctx, location, source)
		if err != nil {
			return err
		}
		if staged != nil {
			defer staged.Close()
			if err := s.checkSize(source.kind, source.Size); err != nil {
				return err
			}
		}
		text, err := contentHeader(source, nil)
		if err != nil {
			return err
		}
		now := time.Now()
		if err := s.checkQuota(ctx, tx.Client(), account, source.Size, now.UnixMilli()); err != nil {
			return err
		}
		digest, err := s.putBlobSource(ctx, tx, source, now.UnixMilli(), uploads)
		if err != nil {
			return err
		}
		entry := fileEntry{
			Entry:  Entry{Path: location, Mode: 0600, Modified: now, Meta: map[string]any{"source": "generated"}},
			digest: &digest, header: text, hidden: chat.Temporary, librarySource: chatOutputSource(chat.Temporary),
			originConversationID: chat.ID, originConversationTitle: chat.Title,
		}
		if err := s.Scope(Space).createFiles(ctx, tx, account, []fileEntry{entry}); err != nil {
			return err
		}
		row, err := tx.File.Query().Where(file.AccountIDEQ(account), file.NamespaceEQ(string(Space)), filePath(location)).Only(ctx)
		if err != nil {
			return err
		}
		if err := tx.ConversationFileReference.Create().SetNodeID(row.ID).SetConversationID(chat.ID).SetSubmissionKey("").Exec(ctx); err != nil {
			return err
		}
		result = chatFile(row)
		if after != nil {
			return after(tx, result)
		}
		return nil
	})
	return result, err
}

func (s *Store) SharedChatPath(ctx context.Context, tx *ent.Tx, actor, rawID, relative string) (string, error) {
	id, err := ResolveFileID(ctx, tx.Client(), rawID)
	if err != nil {
		return "", err
	}
	access, err := resolveShare(ctx, tx.Client(), actor, id, false)
	if err != nil {
		return "", err
	}
	physical, err := sharePath(access, relative)
	if err != nil {
		return "", err
	}
	if Scope(access.node.Namespace) == Space && path.Base(physical) == "SKILL.md" {
		isSkill, err := tx.File.Query().Where(file.AccountIDEQ(access.node.AccountID), file.NamespaceEQ(access.node.Namespace), filePath(path.Dir(physical)), file.MediaClassEQ("skill")).Exist(ctx)
		if err != nil {
			return "", err
		}
		if isSkill {
			physical = path.Dir(physical)
		}
	}
	node, err := tx.File.Query().Where(file.NamespaceEQ(access.node.Namespace), file.AccountIDEQ(access.node.AccountID), filePath(physical)).Only(ctx)
	if err != nil {
		return "", fileError(err)
	}
	return chatFile(node).Path, nil
}

// ConversationWorkspaceFiles resolves readable attachments for a file or virtual directory.
func (s *Store) ConversationWorkspaceFiles(ctx context.Context, tx *ent.Tx, actor, conversation, name string) ([]DownloadContent, error) {
	if IsLibraryAttachmentPath(name) {
		content, err := s.chatAttachmentContent(ctx, tx, actor, conversation, name)
		if err != nil {
			return nil, err
		}
		return []DownloadContent{content}, nil
	}
	if !IsConversationFileDirectory(name) {
		return nil, fs.ErrInvalid
	}
	q := s.workspaceChatQuery(tx.Client(), actor, conversation)
	if name != LibraryFileRoot {
		q.Where(file.PublicIDEQ(ChatFileID(name + "/file")))
	}
	rows, err := q.Order(ent.Asc(file.FieldID)).All(ctx)
	if err != nil {
		return nil, err
	}
	files := make([]DownloadContent, 0, len(rows))
	for _, row := range rows {
		if row.AccountID != actor {
			_, err := s.LibraryEntryTx(ctx, tx, actor, row.PublicID)
			if errors.Is(err, fs.ErrNotExist) || errors.Is(err, fs.ErrPermission) {
				continue
			}
			if err != nil {
				return nil, err
			}
		}
		item := chatFile(row)
		entry := nodeEntry(row)
		entry.Path = item.Path
		if row.MediaClass == "skill" {
			entry.Mode = 0444
		}
		if item.Directory {
			entry.Mode &^= 0222
		}
		data := DownloadContent{Entry: entry.Entry}
		if entry.digest != nil {
			data.Revision = *entry.digest
			data.checksum = entry.checksum
		}
		files = append(files, data)
	}
	return files, nil
}

func (s *Store) workspaceChatQuery(client *ent.Client, actor, chat string) *ent.FileQuery {
	// The direct read rechecks shared grants. Build the listing from the actor's own nodes and accepted grants.
	return client.File.Query().Where(file.Or(file.DigestNotNil(), file.MediaClassIn("skill", "folder")), file.Or(file.LibraryHiddenEQ(false), file.And(file.AccountIDEQ(actor), file.OriginConversationIDEQ(chat))), func(sel *entsql.Selector) {
		d := entsql.Dialect(sel.Dialect())
		r, c := d.Table(ref.Table), d.Table(conversation.Table)
		used := d.Select(r.C(ref.FieldNodeID)).From(r).Join(c).On(c.C(conversation.FieldID), r.C(ref.FieldConversationID)).Where(entsql.And(entsql.EQ(c.C(conversation.FieldAccountID), actor), entsql.Or(entsql.EQ(c.C(conversation.FieldTemporary), false), entsql.EQ(c.C(conversation.FieldID), chat))))
		current := d.Select(r.C(ref.FieldNodeID)).From(r).Where(entsql.EQ(r.C(ref.FieldConversationID), chat))
		kind, scope := sel.C(file.FieldMediaClass), sel.C(file.FieldNamespace)
		catalogFile := entsql.And(entsql.NEQ(kind, ""), entsql.NEQ(kind, "folder"), entsql.NEQ(scope, string(Memory)))
		requiresCurrentReference := entsql.Or(entsql.EQ(kind, "folder"), entsql.And(entsql.EQ(scope, string(Memory)), entsql.EQ(sel.C(file.FieldAccountID), actor)))
		sel.Where(entsql.Or(catalogFile, entsql.And(requiresCurrentReference, entsql.In(sel.C(file.FieldID), current))))
		sel.Where(entsql.Or(entsql.And(entsql.EQ(sel.C(file.FieldAccountID), actor), entsql.NEQ(sel.C(file.FieldOriginConversationID), "")), entsql.In(sel.C(file.FieldID), used)))
	}).WithBlob()
}

// ChatWorkspace makes files produced during temporary runs available to their own Agent.
func (s *Store) ChatWorkspace(conversation string) *ScopedStore {
	return &ScopedStore{storage: s.storage, kind: Space, conversation: conversation}
}

func (s *Store) InheritChatFile(ctx context.Context, tx *ent.Tx, destination, source, publicID string) error {
	id, err := ResolveFileID(ctx, tx.Client(), publicID)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	exists, err := tx.ConversationFileReference.Query().Where(ref.ConversationIDEQ(source), ref.NodeIDEQ(id)).Exist(ctx)
	if err != nil || !exists {
		return err
	}
	err = tx.ConversationFileReference.Create().SetNodeID(id).SetConversationID(destination).SetSubmissionKey("").OnConflictColumns(ref.FieldConversationID, ref.FieldNodeID, ref.FieldSubmissionKey).DoNothing().Exec(ctx)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	return err
}

func (s *Store) PublishTemporaryChatFiles(ctx context.Context, tx *ent.Tx, account, id string) error {
	rows, err := tx.File.Query().Where(file.AccountIDEQ(account), file.OriginConversationIDEQ(id), file.LibraryHiddenEQ(true)).Order(ent.Asc(file.FieldID)).All(ctx)
	if err != nil {
		return err
	}
	for _, row := range rows {
		publish := tx.File.UpdateOneID(row.ID).SetLibraryHidden(false)
		if row.LibrarySource == "uploaded" || row.LibrarySource == pendingChatOutput {
			location, err := s.chatLocation(ctx, tx, account, path.Base(string(row.Path)), row.ID)
			if err != nil {
				return err
			}
			publish.SetPath([]byte(location))
			if row.LibrarySource == pendingChatOutput {
				publish.SetLibrarySource("generated")
			}
		} else if row.LibraryParentID != 0 {
			parent, err := tx.File.Get(ctx, row.LibraryParentID)
			if err != nil && !ent.IsNotFound(err) {
				return err
			}
			folder, parentID := "/", int64(0)
			if parent != nil {
				folder, parentID = string(parent.Path), parent.ID
			}
			if folder != path.Dir(string(row.Path)) {
				location, err := uniqueChatName(ctx, tx, account, folder, parentID, path.Base(string(row.Path)), row.ID)
				if err != nil {
					return err
				}
				publish.SetPath([]byte(location))
			}
		}
		if fs.FileMode(row.Mode).IsDir() {
			publish.SetOriginConversationID("").SetOriginConversationTitle("")
		}
		row, err = publish.Save(ctx)
		if err != nil {
			return err
		}
		if err = s.updateNodeIndex(ctx, tx, row, true); err != nil {
			return err
		}
		if err := s.recordChange(ctx, tx, account, "create", row, "", true); err != nil {
			return err
		}
	}
	return nil
}
