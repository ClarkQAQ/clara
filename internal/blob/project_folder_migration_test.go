package blob

import (
	"encoding/json"
	"errors"
	"io/fs"
	"testing"

	"clara/internal/db/ent/run"
)

func TestMigrateProjectFolders(t *testing.T) {
	store, database := testLibrary(t, 0)
	ctx := t.Context()
	oldRoot := legacyProjectsRoot + "/isolated"
	oldFile := oldRoot + "/old.txt"
	if err := store.Write(ctx, "one", oldFile, []byte("original"), 0600, true, false); err != nil {
		t.Fatal(err)
	}
	old, err := store.Stat(ctx, "one", oldRoot)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Mkdir(ctx, "one", "/Project-\u9694\u79bb-isolated", 0755, false); err != nil {
		t.Fatal(err)
	}
	if err := database.SidebarGroup.Create().SetID("isolated").SetAccountID("one").SetTitle("\u9694\u79bb").
		SetWorkspaceAccess(false).SetPosition(1).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	if err := database.SidebarGroup.Create().SetID("unconfigured").SetAccountID("one").SetTitle("\u5f85\u9009\u62e9").SetPosition(2).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	const chat = "project-chat"
	if err := database.Conversation.Create().SetID(chat).SetAccountID("one").SetGroupID("isolated").SetKind("ordinary").SetTitle("\u9879\u76ee").SetUpdatedAt(0).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	if err := database.Message.Create().SetKey("with-file").SetConversationID(chat).SetRole("user").SetTurnID("").SetBody("file").
		SetAttachments(json.RawMessage(`[{"path":"` + oldFile + `","name":"old.txt"}]`)).SetCreatedAt(0).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	if err := store.MigrateProjectFolders(ctx); err != nil {
		t.Fatal(err)
	}
	if err := store.MigrateProjectFolders(ctx); err != nil {
		t.Fatal(err)
	}
	group, err := database.SidebarGroup.Get(ctx, "isolated")
	if err != nil || nodeIDString(group.WorkspaceFolderID) != old.ID {
		t.Fatalf("project folder identity changed: %v %v", group, err)
	}
	folder, err := ProjectFolder(ctx, database.Client, "one", group.WorkspaceFolderID)
	if err != nil || folder != "/Project-\u9694\u79bb-isolated-2" {
		t.Fatalf("project folder: %s %v", folder, err)
	}
	if _, err := store.Stat(ctx, "one", oldRoot); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("old folder remains: %v", err)
	}
	body, err := store.Read(ctx, "one", folder+"/old.txt")
	if err != nil || string(body) != "original" {
		t.Fatalf("migrated file: %q %v", body, err)
	}
	message, err := database.Message.Query().Only(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var attachments []struct{ Name, Path string }
	if err := json.Unmarshal(message.Attachments, &attachments); err != nil || len(attachments) != 1 || attachments[0].Name != "old.txt" || attachments[0].Path != folder+"/old.txt" {
		t.Fatalf("attachment not remapped: %s, %v", message.Attachments, err)
	}
	group, err = database.SidebarGroup.Get(ctx, "unconfigured")
	if err != nil || group.WorkspaceFolderID != 0 {
		t.Fatalf("old account-wide access retained: %v %v", group, err)
	}
	if err := database.Run.Create().SetID("active").SetConversationID(chat).SetKind(run.KindOrdinary).
		SetState(run.StateQueued).SetSequence(1).SetStartedAt(0).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	if err := store.Rename(ctx, "one", folder, "/moved"); !errors.Is(err, ErrProjectFolderInUse) {
		t.Fatalf("moved an active project folder: %v", err)
	}
	if err := store.Remove(ctx, "one", folder, true); !errors.Is(err, ErrProjectFolderInUse) {
		t.Fatalf("removed an active project folder: %v", err)
	}
	if err := database.Run.UpdateOneID("active").SetState(run.StateCompleted).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	if err := store.Rename(ctx, "one", folder, "/moved"); err != nil {
		t.Fatal(err)
	}
	if err := store.Remove(ctx, "one", "/moved", true); err != nil {
		t.Fatal(err)
	}
	id, err := storageID(old.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ProjectFolder(ctx, database.Client, "one", id); !errors.Is(err, ErrProjectFolderRequired) {
		t.Fatalf("removed project folder was still usable: %v", err)
	}
	items, err := store.ListTrash(ctx, "one", "", 1)
	if err != nil || len(items) != 1 {
		t.Fatalf("missing project folder in recycle bin: %v %v", items, err)
	}
	if err := store.RestoreTrash(ctx, "one", items[0].ID); err != nil {
		t.Fatal(err)
	}
	if name, err := ProjectFolder(ctx, database.Client, "one", id); err != nil || name != "/moved" {
		t.Fatalf("restored project folder was not rebound: %q %v", name, err)
	}
}
