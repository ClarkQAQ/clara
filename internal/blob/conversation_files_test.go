package blob

import (
	"errors"
	"io/fs"
	"os"
	"testing"
	"time"

	"clara/internal/db/ent"
	"clara/internal/db/ent/conversation"
	"clara/internal/db/ent/file"
	"clara/internal/db/ent/submission"
)

func TestConversationFilesKeepProvenanceAndRecycleIndependently(t *testing.T) {
	t.Run("SQLite", func(t *testing.T) {
		t.Setenv("TEST_POSTGRES_DSN", "")
		checkConversationFileProvenance(t)
	})
	t.Run("PostgreSQL", func(t *testing.T) {
		if os.Getenv("TEST_POSTGRES_DSN") == "" {
			t.Skip("TEST_POSTGRES_DSN is not configured")
		}
		checkConversationFileProvenance(t)
	})
}

func checkConversationFileProvenance(t *testing.T) {
	store, db := testLibrary(t, 0)
	ctx := t.Context()
	const staged = "/conversation/50ad1e32-c7d3-4ed8-a7cb-16788b3f75fd/note.txt"
	const generated = "/conversation/generated/note.txt"
	const temp = "/conversation/temporary/note.txt"
	writeSpace := func(name string) {
		t.Helper()
		if err := store.Write(ctx, "one", name, []byte("original"), 0600, true, false); err != nil {
			t.Fatal(err)
		}
	}
	writeSpace("/note.txt")
	writeSpace("/folder/child.txt")
	for _, id := range []string{"chat", "temporary"} {
		if err := db.Conversation.Create().SetID(id).SetAccountID("one").SetTitle("\u6765\u6e90\u5bf9\u8bdd").
			SetKind(conversation.KindOrdinary).SetTemporary(id == "temporary").SetUpdatedAt(1).Exec(ctx); err != nil {
			t.Fatal(err)
		}
	}
	if err := store.Scope(ConversationFiles).Write(ctx, "one", staged, []byte("uploaded"), 0600, false, false); err != nil {
		t.Fatal(err)
	}
	if err := store.WriteConversationFile(ctx, "one", "temporary", "\u4e34\u65f6\u5bf9\u8bdd", temp, []byte("temporary"), nil); err != nil {
		t.Fatal(err)
	}
	if err := db.Write(ctx, func(tx *ent.Tx) error {
		if _, err := db.LockAccount(ctx, tx, "one"); err != nil {
			return err
		}
		if err := tx.Submission.Create().SetConversationID("chat").SetKey("pending").SetBody("send this").
			SetMode(submission.ModeQueue).SetStatus(submission.StatusQueued).SetCreatedAt(1).Exec(ctx); err != nil {
			return err
		}
		if err := store.AttachConversationFile(ctx, tx, "one", "chat", "old title", "/note.txt", generated, Space); err != nil {
			return err
		}
		if err := tx.File.Update().Where(filePath(generated), file.AccountIDEQ("one")).SetModifiedAt(1).Exec(ctx); err != nil {
			return err
		}
		return store.AttachConversationFile(ctx, tx, "one", "chat", "old title", staged, staged, ConversationFiles, "pending")
	}); err != nil {
		t.Fatal(err)
	}
	list := func(account, term, cursor string, limit int) ([]ConversationFile, string) {
		t.Helper()
		files, next, err := store.ListConversationFiles(ctx, account, term, cursor, limit)
		if err != nil {
			t.Fatal(err)
		}
		return files, next
	}
	if files, next := list("one", "\u6765\u6e90", "", 1); len(files) != 1 || files[0].Path != generated || next != "" {
		t.Fatalf("visible files = %+v, %q", files, next)
	}
	if files, _ := list("two", "", "", 1); len(files) != 0 {
		t.Fatalf("other account can see %+v", files)
	}
	if err := db.Submission.Update().Where(submission.KeyEQ("pending")).SetStatus(submission.StatusDelivered).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	files, next := list("one", "note.txt", "", 1)
	if len(files) != 1 || files[0].Path != staged || next == "" {
		t.Fatalf("first page = %+v, %q", files, next)
	}
	second, next := list("one", "note.txt", next, 1)
	if len(second) != 1 || second[0].Path != generated || next != "" || files[0].ID == second[0].ID {
		t.Fatalf("second page = %+v, %q", second, next)
	}
	folder, err := store.Stat(ctx, "one", "/folder")
	if err != nil {
		t.Fatal(err)
	}
	child, err := store.Stat(ctx, "one", "/folder/child.txt")
	if err != nil {
		t.Fatal(err)
	}
	selected := []DeleteFileTarget{{ID: folder.ID, Path: folder.Path, Recursive: true}, {ID: child.ID, Path: child.Path},
		{ID: files[0].ID, Path: files[0].Path, ConversationFile: true}}
	invalid := append(selected, DeleteFileTarget{ID: second[0].ID, Path: second[0].Path, ConversationFile: false})
	if err := store.DeleteFiles(ctx, "one", invalid); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("deleting mismatched selections: %v", err)
	}
	if _, err := store.Stat(ctx, "one", child.Path); err != nil {
		t.Fatalf("failing batch deleted a file: %v", err)
	}
	if err := store.DeleteFiles(ctx, "one", selected); err != nil {
		t.Fatal(err)
	}
	if err := db.Write(ctx, func(tx *ent.Tx) error {
		if _, err := db.LockAccount(ctx, tx, "one"); err != nil {
			return err
		}
		if err := store.DeleteConversationFiles(ctx, tx, "one", "chat", "\u6700\u7ec8\u6807\u9898", false); err != nil {
			return err
		}
		return tx.Conversation.DeleteOneID("chat").Exec(ctx)
	}); err != nil {
		t.Fatal(err)
	}
	remaining, _ := list("one", "\u6700\u7ec8\u6807\u9898", "", 10)
	if len(remaining) != 1 || remaining[0].Path != generated || !remaining[0].ConversationDeleted {
		t.Fatalf("retained files = %+v", remaining)
	}
	trash, err := store.ListTrash(ctx, "one", "", 10)
	if err != nil || len(trash) != 2 {
		t.Fatalf("trash = %+v, %v", trash, err)
	}
	for _, item := range trash {
		if err := store.RestoreTrash(ctx, "one", item.ID); err != nil {
			t.Fatal(err)
		}
	}
	remaining, _ = list("one", "\u6700\u7ec8\u6807\u9898", "", 10)
	if len(remaining) != 2 || remaining[0].ID != files[0].ID || !remaining[0].ConversationDeleted {
		t.Fatalf("restored files = %+v", remaining)
	}
	if body, err := store.Read(ctx, "one", "/note.txt"); err != nil || string(body) != "original" {
		t.Fatalf("original library bytes = %q, %v", body, err)
	}
	if body, err := store.Scope(ConversationFiles).Read(ctx, "one", staged); err != nil || string(body) != "uploaded" {
		t.Fatalf("restored attachment bytes = %q, %v", body, err)
	}
	const unused = "/conversation/unused/note.txt"
	if err := store.Scope(ConversationFiles).Write(ctx, "one", unused, []byte("draft"), 0600, false, false); err != nil {
		t.Fatal(err)
	}
	if err := store.PurgeExpiredTrash(ctx, time.Now().Add(2*store.TrashRetention())); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Scope(ConversationFiles).Read(ctx, "one", unused); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("expired unfinished upload was not removed: %v", err)
	}
	if _, err := store.Scope(ConversationFiles).Read(ctx, "one", generated); err != nil {
		t.Fatalf("cleanup removed attached files: %v", err)
	}
}
