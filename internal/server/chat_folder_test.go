package server

import (
	"strings"
	"testing"

	ent "clara/ent/cloud"
	"clara/ent/cloud/conversation"
	"clara/internal/config"
	v1 "clara/internal/rpc/cloud/v1"
	blob "clara/internal/selected/storage/cloud"
	store "clara/internal/store/cloud"
	"connectrpc.com/connect"
)

func TestChatFolderPreference(t *testing.T) {
	forEachServerDatabase(t, func(t *testing.T, db *store.Store) {
		ctx := t.Context()
		f := testLibraryWithStore(t, config.Env{DataRoot: t.TempDir(), BlobBackend: "localfs", MaxFileBytes: 1 << 20}, db)
		s := f.app.Blobs
		t.Cleanup(s.Close)
		check := func(err error) {
			t.Helper()
			if err != nil {
				t.Fatal(err)
			}
		}
		read := func(id, path string, version int64) {
			t.Helper()
			result, err := f.app.endpoints().GetPreferences(ctx, wikiRequest(f, "one", &v1.GetPreferencesRequest{}))
			check(err)
			p := result.Msg.Preferences
			if p.ChatFolderId != id || p.ChatFolderPath != path || p.ChatFolderVersion != version {
				t.Fatalf("folder %q %q v%d, want %q %q v%d", p.ChatFolderId, p.ChatFolderPath, p.ChatFolderVersion, id, path, version)
			}
		}
		set := func(id string, version int64) error {
			_, err := f.app.endpoints().UpdateChatFolder(ctx, wikiRequest(f, "one", &v1.UpdateChatFolderRequest{FolderId: id, Version: version}))
			return err
		}
		read("", "/对话文件", 0)
		create := func(owner, name, parent string) string {
			t.Helper()
			entry, err := s.CreateLibraryNode(ctx, owner, "folder", name, parent)
			check(err)
			return entry.ID
		}
		parent := create("one", "work", "root")
		id := create("one", "files", parent)
		other := create("two", "private", "root")
		check(s.Write(ctx, "one", "/original.txt", []byte("original"), 0600, false, false))
		original, err := s.Stat(ctx, "one", "/original.txt")
		check(err)
		for _, invalid := range []string{original.ID, other, "missing"} {
			if err := set(invalid, 0); connect.CodeOf(err) != connect.CodeInvalidArgument {
				t.Fatalf("accepted invalid folder %q: %v", invalid, err)
			}
		}
		check(set(id, 0))
		if err := set("root", 0); connect.CodeOf(err) != connect.CodeAborted {
			t.Fatalf("stale preference: %v", err)
		}
		read(id, "/work/files", 1)
		chat, err := db.Conversation.Create().SetID("chat").SetAccountID("one").SetKind(conversation.KindOrdinary).
			SetTitle("test").SetUpdatedAt(1).Save(ctx)
		check(err)
		upload := func(key string) blob.ChatFile {
			t.Helper()
			item, _, err := s.CreateChatUpload(ctx, "one", key, "report.txt", strings.NewReader("chat file"))
			check(err)
			return item
		}
		send := func(item blob.ChatFile, want string) {
			t.Helper()
			check(db.Write(ctx, func(tx *ent.Tx) error {
				if _, err := db.LockAccount(ctx, tx, "one"); err != nil {
					return err
				}
				_, err := s.ReferenceChatInput(ctx, tx, chat, item.Path, item.ID)
				return err
			}))
			entry, err := s.LibraryEntry(ctx, "one", item.ID)
			check(err)
			if entry.Path != want {
				t.Fatalf("published to %s, want %s", entry.Path, want)
			}
		}
		draft := upload("draft")
		check(s.Rename(ctx, "one", "/work", "/renamed"))
		read(id, "/renamed/files", 1)
		send(draft, "/renamed/files/report.txt")
		check(s.MoveLibraryNodes(ctx, "one", []string{id}, "root"))
		read(id, "/files", 1)
		send(upload("second"), "/files/report (1).txt")
		check(set("root", 1))
		read("root", "/", 2)
		send(upload("third"), "/report.txt")
		check(set("", 2))
		read("", blob.DefaultChatFolder, 3)
		previous, err := s.Stat(ctx, "one", "/files/report.txt")
		check(err)
		if previous.ID != draft.ID || upload("draft").ID != draft.ID {
			t.Fatal("changing destination changed an existing attachment")
		}
		check(set(id, 3))
		check(s.MoveLibraryNodes(ctx, "one", []string{id}, parent))
		draft = upload("pending")
		check(s.RemoveLibraryNode(ctx, "one", parent))
		read("", blob.DefaultChatFolder, 5)
		send(draft, blob.DefaultChatFolder+"/"+draft.Name)
		folder, err := s.Stat(ctx, "one", blob.DefaultChatFolder)
		check(err)
		check(s.Rename(ctx, "one", blob.DefaultChatFolder, "/inbox"))
		read(folder.ID, "/inbox", 5)
		output, err := s.CreateChatOutput(ctx, "one", chat.ID, "voice.wav", []byte("voice"), nil)
		check(err)
		item, err := s.LibraryEntry(ctx, "one", output.ID)
		check(err)
		if item.Path != "/inbox/voice.wav" {
			t.Fatalf("generated attachment: %s", item.Path)
		}
	})
}
