package blob

import (
	"errors"
	"fmt"
	"io/fs"
	"testing"

	ent "clara/ent/cloud"
	"clara/ent/cloud/conversation"
)

func TestDirectoryListingsPastTenThousandEntries(t *testing.T) {
	ctx := t.Context()
	store, db := testLibrary(t, 0)
	chat, err := db.Conversation.Create().SetID("chat").SetAccountID("one").SetKind(conversation.KindOrdinary).SetTitle("batch").SetUpdatedAt(1).Save(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Mkdir(ctx, "one", "/shared", 0755, false); err != nil {
		t.Fatal(err)
	}
	folder, err := store.Stat(ctx, "one", "/shared")
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Write(ctx, "one", "/source", []byte("data"), 0600, false, false); err != nil {
		t.Fatal(err)
	}
	digest, err := store.Revision(ctx, "one", "/source")
	if err != nil {
		t.Fatal(err)
	}
	folderID, err := ResolveFileID(ctx, db.Client, folder.ID)
	if err != nil {
		t.Fatal(err)
	}
	const count = 10001
	var attachment ChatFile
	if err := db.Write(ctx, func(tx *ent.Tx) error {
		var err error
		attachment, err = store.ReferenceChatInput(ctx, tx, chat, LibraryFileRoot+"/"+folder.ID+"/shared", "")
		if err != nil {
			return err
		}
		for offset := 0; offset < count; offset += fileBatchSize {
			rows := make([]*ent.FileCreate, 0, fileBatchSize)
			for i := offset; i < min(count, offset+fileBatchSize); i++ {
				name := fmt.Sprintf("/%05d", count-1-i)
				entry := tx.File.Create().SetAccountID("one").SetNamespace(string(Space)).SetMode(0644).SetModifiedAt(1).SetDigest(digest)
				entry.SetPath([]byte("/shared" + name)).SetLibraryParentID(folderID).SetMediaClass("text").SetOriginConversationID(chat.ID)
				rows = append(rows, entry)
			}
			if err := tx.File.CreateBulk(rows...).Exec(ctx); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	workspace, err := store.List(ctx, "one", "/shared")
	if err != nil || len(workspace) != count {
		t.Fatalf("workspace contains %d files: %v", len(workspace), err)
	}
	snapshot, err := store.PrepareTransferSource(ctx, "one", "/shared")
	if err != nil {
		t.Fatal(err)
	}
	for offset := 0; offset < count; {
		entries, total, err := snapshot.Page(ctx, "/", offset, 256)
		if err != nil || total != count || len(entries) == 0 {
			t.Fatalf("transfer page at %d = %d/%d, %v", offset, len(entries), total, err)
		}
		for i, entry := range entries {
			content, err := snapshot.Download(ctx, entry.Path)
			if err != nil || content.Path != workspace[offset+i].Path || content.Revision != digest {
				t.Fatalf("transfer entry %d: %+v, %v", offset+i, content, err)
			}
		}
		offset += len(entries)
	}
	if err := snapshot.Check(ctx); err != nil {
		t.Fatal(err)
	}
	if err := db.Read(ctx, func(tx *ent.Tx) error {
		folder, err := store.ListChatFolder(ctx, tx, "one", chat.ID, attachment.Path)
		if err != nil {
			return err
		}
		if len(folder) != count {
			return fmt.Errorf("folder contains %d files", len(folder))
		}
		files, err := store.ConversationWorkspaceFiles(ctx, tx, "one", chat.ID, LibraryFileRoot)
		if err != nil {
			return err
		}
		if len(files) != count+1 {
			return fmt.Errorf("conversation contains %d files", len(files))
		}
		byID := make(map[string]DownloadContent, len(files))
		for _, file := range files {
			byID[ChatFileID(file.Path)] = file
		}
		for i := range count {
			name := fmt.Sprintf("/%05d", i)
			if workspace[i].Path != "/shared"+name || folder[i].Path != attachment.Path+name || folder[i].Mode&0222 != 0 || byID[workspace[i].ID].Revision != digest {
				return fmt.Errorf("inconsistent directory entry at %d", i)
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func TestLargeDeleteSelectionDeduplicatesAndRejectsConflictsAtomically(t *testing.T) {
	ctx := t.Context()
	store, _ := testLibrary(t, 0)
	if err := store.Write(ctx, "one", "/delete", []byte("x"), 0600, false, false); err != nil {
		t.Fatal(err)
	}
	row, err := store.Stat(ctx, "one", "/delete")
	if err != nil {
		t.Fatal(err)
	}
	targets := make([]DeleteFileTarget, 10001)
	for i := range targets {
		targets[i] = DeleteFileTarget{ID: row.ID, Path: row.Path}
	}
	targets[len(targets)-1].Path = "/other"
	if err := store.DeleteFiles(ctx, "one", targets); !errors.Is(err, fs.ErrInvalid) {
		t.Fatalf("conflicting selection: %v", err)
	}
	if _, err := store.Stat(ctx, "one", row.Path); err != nil {
		t.Fatalf("failed selection removed the file: %v", err)
	}
	targets[len(targets)-1] = targets[0]
	if err := store.DeleteFiles(ctx, "one", targets); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Stat(ctx, "one", row.Path); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("file still present: %v", err)
	}
}
