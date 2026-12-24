package blob

import (
	"errors"
	"fmt"
	"io/fs"
	"strings"
	"testing"

	ent "clara/ent/cloud"
	"clara/ent/cloud/conversation"
)

func TestChatLibrarySharesCurrentContentAndRecyclesLastReference(t *testing.T) {
	store, db := testLibrary(t, 0)
	ctx := t.Context()
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	createChat := func(id string, temporary bool) *ent.Conversation {
		t.Helper()
		row, err := db.Conversation.Create().SetID(id).SetAccountID("one").SetKind(conversation.KindOrdinary).SetTitle(id).SetTemporary(temporary).SetUpdatedAt(1).Save(ctx)
		check(err)
		return row
	}
	first, second := createChat("first", false), createChat("second", false)
	check(store.Write(ctx, "one", "/note.txt", []byte("original"), 0600, false, false))
	input, _, err := store.CreateChatUpload(ctx, "one", "request", "note.txt", strings.NewReader("upload"))
	check(err)
	if !ValidFileID(input.ID) || ChatFileID(input.Path) != input.ID {
		t.Fatalf("upload identity = %+v", input)
	}
	internalID, err := ResolveFileID(ctx, db.Client, input.ID)
	check(err)
	legacyID := fmt.Sprint(internalID)
	if _, err := store.ChatFileContent(ctx, "one", LibraryFileRoot+"/"+legacyID+"/"+input.Name); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("numeric attachment path = %v", err)
	}
	if _, err := store.LibraryEntry(ctx, "one", legacyID); !errors.Is(err, fs.ErrInvalid) {
		t.Fatalf("numeric library ID = %v", err)
	}
	retry, _, err := store.CreateChatUpload(ctx, "one", "request", "note.txt", strings.NewReader("upload"))
	check(err)
	if input != retry || input.Name != "note.txt" {
		t.Fatalf("allocation = %+v, retry = %+v", input, retry)
	}
	if _, err := store.Stat(ctx, "one", DefaultChatFolder+"/"+input.Name); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("draft visible: %v", err)
	}
	attach := func(chat *ent.Conversation, name string) ChatFile {
		t.Helper()
		var item ChatFile
		check(db.Write(ctx, func(tx *ent.Tx) error {
			var err error
			item, err = store.ReferenceChatFile(ctx, tx, chat, Space, name, "")
			return err
		}))
		return item
	}
	original := attach(first, "/note.txt")
	if got := attach(first, input.Path); got.ID != input.ID {
		t.Fatalf("attachment copied: %+v", got)
	}
	if got := attach(second, input.Path); got.ID != input.ID {
		t.Fatalf("forward copied: %+v", got)
	}
	check(store.Rename(ctx, "one", DefaultChatFolder+"/"+input.Name, "/renamed.txt"))
	check(store.Write(ctx, "one", "/renamed.txt", []byte("current"), 0600, false, true))
	updated, _, err := store.CreateChatUpload(ctx, "one", "request", "note.txt", strings.NewReader("upload"))
	check(err)
	if updated.ID != input.ID || updated.Name != "renamed.txt" {
		t.Fatalf("upload retry after edit: %+v", updated)
	}
	content, err := store.ChatFileContent(ctx, "one", input.Path)
	check(err)
	data, err := store.ReadDownload(ctx, content)
	check(err)
	if string(data) != "current" {
		t.Fatalf("old handle returned %q", data)
	}
	refs, err := store.ChatFileConversations(ctx, "one", ChatFileID(input.Path))
	check(err)
	if len(refs) != 2 {
		t.Fatalf("references = %+v", refs)
	}
	release := func(id string) {
		t.Helper()
		check(db.Write(ctx, func(tx *ent.Tx) error { return store.ReleaseChatFiles(ctx, tx, "one", id, true) }))
	}
	release(first.ID)
	_, err = store.ChatFileContent(ctx, "one", input.Path)
	check(err)
	release(second.ID)
	if _, err := store.ChatFileContent(ctx, "one", input.Path); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("removed handle = %v", err)
	}
	_, err = store.ChatFileContent(ctx, "one", original.Path)
	check(err)
	trash, err := store.ListTrash(ctx, "one", "", 10)
	check(err)
	if len(trash) != 1 || trash[0].Path != "/renamed.txt" {
		t.Fatalf("trash = %+v", trash)
	}
	check(store.RestoreTrash(ctx, "one", trash[0].ID))
	_, err = store.ChatFileContent(ctx, "one", input.Path)
	check(err)
	temp := createChat("temporary", true)
	hidden, _, err := store.CreateChatUpload(ctx, "one", "private", "draft.txt", strings.NewReader("private"))
	check(err)
	attach(temp, hidden.Path)
	listing, err := store.LibraryList(ctx, "one", LibraryFilter{Query: "draft.txt"})
	check(err)
	if len(listing.Entries) != 0 {
		t.Fatalf("temporary indexed: %+v", listing)
	}
	err = db.Write(ctx, func(tx *ent.Tx) error {
		_, err := store.ReferenceChatFile(ctx, tx, first, Space, hidden.Path, "")
		return err
	})
	if !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("temporary file forwarded into other chat: %v", err)
	}
	release(temp.ID)
	if _, err := store.ChatFileContent(ctx, "one", hidden.Path); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("temporary file retained: %v", err)
	}
}

func TestChatAttachmentSnapshotsImportantMemory(t *testing.T) {
	store, db := testLibrary(t, 0)
	ctx := t.Context()
	chat, err := db.Conversation.Create().SetID("chat").SetAccountID("one").SetKind(conversation.KindOrdinary).SetTitle("Chat").SetUpdatedAt(1).Save(ctx)
	if err != nil {
		t.Fatal(err)
	}
	memory := store.Scope(Memory)
	if err := memory.Write(ctx, "one", MemoryPath, []byte("original memory"), 0600, false, true); err != nil {
		t.Fatal(err)
	}
	live, err := memory.Stat(ctx, "one", MemoryPath)
	if err != nil {
		t.Fatal(err)
	}
	var sent ChatFile
	if err := db.Write(ctx, func(tx *ent.Tx) error {
		var err error
		sent, err = store.ReferenceChatFile(ctx, tx, chat, Memory, MemoryPath, "")
		return err
	}); err != nil {
		t.Fatal(err)
	}
	entry, err := store.LibraryEntry(ctx, "one", sent.ID)
	if err != nil || sent.ID == live.ID || entry.Scope != Space || entry.Source != "generated" {
		t.Fatalf("memory was not snapshotted: %+v, %+v, %v", sent, entry, err)
	}
	if err := memory.Write(ctx, "one", MemoryPath, []byte("updated memory"), 0600, false, true); err != nil {
		t.Fatal(err)
	}
	content, err := store.ChatFileContent(ctx, "one", sent.Path)
	if err != nil {
		t.Fatal(err)
	}
	if body, err := store.ReadDownload(ctx, content); err != nil || string(body) != "original memory" {
		t.Fatalf("attachment changed with the memory: %q, %v", body, err)
	}
}

func TestLegacyImportantMemoryAttachmentRequiresSavedReference(t *testing.T) {
	store, db := testLibrary(t, 0)
	ctx := t.Context()
	memory := store.Scope(Memory)
	if err := memory.Write(ctx, "one", MemoryPath, []byte("owner memory"), 0600, false, true); err != nil {
		t.Fatal(err)
	}
	live, err := memory.Stat(ctx, "one", MemoryPath)
	if err != nil {
		t.Fatal(err)
	}
	legacyPath := LibraryFileRoot + "/" + live.ID + MemoryPath
	if _, err := store.ChatFileContent(ctx, "one", legacyPath); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("unreferenced memory accessed as an attachment: %v", err)
	}
	ownerChat, err := db.Conversation.Create().SetID("legacy").SetAccountID("one").SetKind(conversation.KindOrdinary).SetTitle("Legacy").SetTemporary(true).SetUpdatedAt(1).Save(ctx)
	if err != nil {
		t.Fatal(err)
	}
	otherChat, err := db.Conversation.Create().SetID("other").SetAccountID("one").SetKind(conversation.KindOrdinary).SetTitle("Other").SetUpdatedAt(1).Save(ctx)
	if err != nil {
		t.Fatal(err)
	}
	id, err := ResolveFileID(ctx, db.Client, live.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := db.ConversationFileReference.Create().SetNodeID(id).SetConversationID(ownerChat.ID).SetSubmissionKey("").Exec(ctx); err != nil {
		t.Fatal(err)
	}
	content, err := store.ChatFileContent(ctx, "one", legacyPath)
	if err != nil {
		t.Fatal(err)
	}
	if body, err := store.ReadDownload(ctx, content); err != nil || string(body) != "owner memory" {
		t.Fatalf("saved legacy attachment: %q, %v", body, err)
	}
	if _, err := store.ChatFileContent(ctx, "two", legacyPath); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("legacy attachment crossed accounts: %v", err)
	}
	if _, err := store.ChatFileConversations(ctx, "one", live.ID); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("legacy memory available through the library: %v", err)
	}
	if err := db.Read(ctx, func(tx *ent.Tx) error {
		files, err := store.ConversationWorkspaceFiles(ctx, tx, "one", ownerChat.ID, LibraryFileRoot)
		if err != nil || len(files) != 1 || files[0].Path != legacyPath {
			return fmt.Errorf("legacy attachment missing from its own chat: %+v, %v", files, err)
		}
		files, err = store.ConversationWorkspaceFiles(ctx, tx, "one", otherChat.ID, LibraryFileRoot)
		if err != nil || len(files) != 0 {
			return fmt.Errorf("legacy attachment listed in an unrelated chat: %+v, %v", files, err)
		}
		_, err = store.ConversationWorkspaceFiles(ctx, tx, "one", otherChat.ID, legacyPath)
		return err
	}); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("legacy attachment readable in an unrelated chat: %v", err)
	}
	if err := db.Write(ctx, func(tx *ent.Tx) error {
		_, err := store.ReferenceChatInput(ctx, tx, otherChat, legacyPath, "")
		return err
	}); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("legacy memory accepted as a new live attachment: %v", err)
	}
}

func TestConcurrentChatUploadRetriesReturnOneNode(t *testing.T) {
	store, db := testLibrary(t, 0)
	ctx := t.Context()
	release := make(chan struct{})
	type result struct {
		key  string
		file ChatFile
		err  error
	}
	results := make(chan result, 12)
	for i := range cap(results) {
		go func() {
			<-release
			key := fmt.Sprintf("request-%d", i%3)
			f, _, err := store.CreateChatUpload(ctx, "one", key, "report.md", strings.NewReader("body"))
			results <- result{key, f, err}
		}()
	}
	close(release)
	ids := map[string]string{}
	names := map[string]bool{}
	for range cap(results) {
		r := <-results
		if r.err != nil {
			t.Fatal(r.err)
		}
		if id := ids[r.key]; id != "" && id != r.file.ID {
			t.Fatalf("retry produced a new ID for %s", r.key)
		}
		ids[r.key] = r.file.ID
		names[r.file.Name] = true
	}
	count, err := db.ChatFileUpload.Query().Count(ctx)
	if err != nil || count != 3 || len(ids) != 3 || len(names) != 3 {
		t.Fatalf("upload records = %d, ids = %v, names = %v, %v", count, ids, names, err)
	}
}

func TestTemporaryAgentWorkspacePublishesGeneratedFiles(t *testing.T) {
	store, db := testLibrary(t, 0)
	ctx := t.Context()
	chat, err := db.Conversation.Create().SetID("temp").SetAccountID("one").SetKind(conversation.KindOrdinary).SetTitle("Temporary").SetTemporary(true).SetUpdatedAt(1).Save(ctx)
	if err != nil {
		t.Fatal(err)
	}
	workspace := store.ChatWorkspace(chat.ID)
	if err := workspace.Write(ctx, "one", "/generated.md", []byte("draft"), 0600, false, false); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Read(ctx, "one", "/generated.md"); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("draft published early: %v", err)
	}
	data, err := workspace.Read(ctx, "one", "/generated.md")
	if err != nil || string(data) != "draft" {
		t.Fatalf("agent draft read: %q, %v", data, err)
	}
	if err := workspace.Mkdir(ctx, "one", "/hidden-dir", 0755, false); err != nil {
		t.Fatal(err)
	}
	if err := workspace.Copy(ctx, "one", "/generated.md", "/hidden-dir/copy.md"); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Stat(ctx, "one", "/hidden-dir"); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("temporary directory published: %v", err)
	}
	if err := workspace.Remove(ctx, "one", "/hidden-dir", true); err != nil {
		t.Fatal(err)
	}
	trash, err := store.ListTrash(ctx, "one", "", 10)
	if err != nil || len(trash) != 0 {
		t.Fatalf("temporary removal left trash: %+v, %v", trash, err)
	}
	if err := store.Mkdir(ctx, "one", "/folder", 0755, false); err != nil {
		t.Fatal(err)
	}
	if err := workspace.Write(ctx, "one", "/folder/report.md", []byte("draft"), 0600, false, false); err != nil {
		t.Fatal(err)
	}
	if err := store.Rename(ctx, "one", "/folder", "/moved"); err != nil {
		t.Fatal(err)
	}
	var handle ChatFile
	if err := db.Write(ctx, func(tx *ent.Tx) error {
		ref, err := store.ReferenceChatFile(ctx, tx, chat, Space, "/generated.md", "")
		handle = ref
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if err := db.Write(ctx, func(tx *ent.Tx) error {
		if err := store.PublishTemporaryChatFiles(ctx, tx, "one", chat.ID); err != nil {
			return err
		}
		return tx.Conversation.UpdateOneID(chat.ID).SetTemporary(false).Exec(ctx)
	}); err != nil {
		t.Fatal(err)
	}
	if body, err := store.Read(ctx, "one", "/moved/report.md"); err != nil || string(body) != "draft" {
		t.Fatalf("published file in renamed folder = %q, %v", body, err)
	}
	entry, err := store.LibraryEntry(ctx, "one", handle.ID)
	if err != nil || entry.Source != "generated" || entry.Hidden {
		t.Fatalf("published entry: %+v, %v", entry, err)
	}
}

func TestChatFolderTemporaryAttachmentsFollowDestination(t *testing.T) {
	s, db := testLibrary(t, 0)
	ctx := t.Context()
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	chat, err := db.Conversation.Create().SetID("tmp").SetAccountID("one").SetKind(conversation.KindOrdinary).
		SetTitle("draft").SetTemporary(true).SetUpdatedAt(1).Save(ctx)
	check(err)
	check(s.Write(ctx, "one", DefaultChatFolder, []byte("existing file"), 0600, false, false))
	upload, _, err := s.CreateChatUpload(ctx, "one", "manifest", "SKILL.md", strings.NewReader("---\ntype: skill\ntitle: demo\n---\nBody"))
	check(err)
	const initial = "/对话文件 (1)"
	folder, err := s.Stat(ctx, "one", initial)
	check(err)
	check(s.Rename(ctx, "one", initial, "/later"))
	check(db.Write(ctx, func(tx *ent.Tx) error {
		if _, err := db.LockAccount(ctx, tx, "one"); err != nil {
			return err
		}
		_, err := s.ReferenceChatInput(ctx, tx, chat, upload.Path, "submission")
		return err
	}))
	voice, err := s.CreateChatOutput(ctx, "one", chat.ID, "voice.wav", []byte("voice"), nil)
	check(err)
	check(s.ChatWorkspace(chat.ID).Write(ctx, "one", "/project/report.txt", []byte("work"), 0600, true, false))
	item, err := s.LibraryEntry(ctx, "one", folder.ID)
	check(err)
	if item.Kind != "folder" {
		t.Fatalf("staged attachment changed folder kind to %s", item.Kind)
	}
	files, err := s.List(ctx, "one", "/later")
	check(err)
	if len(files) != 0 {
		t.Fatalf("temporary attachments visible: %+v", files)
	}
	check(s.Remove(ctx, "one", "/later", true))
	check(s.Remove(ctx, "one", DefaultChatFolder, false))
	check(s.Write(ctx, "one", DefaultChatFolder+"/voice.wav", []byte("existing"), 0600, true, false))
	check(db.Write(ctx, func(tx *ent.Tx) error {
		if _, err := db.LockAccount(ctx, tx, "one"); err != nil {
			return err
		}
		return s.PublishTemporaryChatFiles(ctx, tx, "one", chat.ID)
	}))
	for id, target := range map[string]string{voice.ID: DefaultChatFolder + "/voice (1).wav", upload.ID: DefaultChatFolder + "/SKILL (1).md"} {
		entry, err := s.LibraryEntry(ctx, "one", id)
		check(err)
		if entry.Path != target {
			t.Errorf("published to %s, want %s", entry.Path, target)
		}
	}
	if _, err := s.Stat(ctx, "one", "/project/report.txt"); err != nil {
		t.Fatal(err)
	}
}

func TestChatFolderReusesExistingDirectory(t *testing.T) {
	s, _ := testLibrary(t, 0)
	ctx := t.Context()
	folder, err := s.CreateLibraryNode(ctx, "one", "folder", "对话文件", "root")
	if err != nil {
		t.Fatal(err)
	}
	upload, _, err := s.CreateChatUpload(ctx, "one", "cancel", "note.txt", strings.NewReader("note"))
	if err != nil {
		t.Fatal(err)
	}
	if err := s.DiscardChatUpload(ctx, "one", upload.Path); err != nil {
		t.Fatal(err)
	}
	if _, err := s.UploadedChatFile(ctx, "one", "cancel"); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("canceled upload retained: %v", err)
	}
	roots, err := s.List(ctx, "one", "/")
	if err != nil || len(roots) != 1 || roots[0].ID != folder.ID {
		t.Fatalf("default folder not reused: %+v, %v", roots, err)
	}
}
