package server

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"testing"
	"time"

	v1 "clara/internal/rpc/cloud/v1"
	"clara/internal/selected/storage/cloud"
	store "clara/internal/store/cloud"
)

func TestResidentProjectsUpdateOpenWorkspace(t *testing.T) {
	forEachServerDatabase(t, func(t *testing.T, db *store.Store) {
		fixture, client := testConversationStreams(t, db)
		app := fixture.app
		ctx, cancel := context.WithTimeout(t.Context(), 12*time.Second)
		defer cancel()
		token := fixture.token["one"]

		clara, err := client.GetClara(ctx, preferenceRequest(&v1.GetClaraRequest{}, token))
		if err != nil {
			t.Fatal(err)
		}
		workspace, err := client.WatchConversationWorkspace(ctx, preferenceRequest(&v1.WatchConversationWorkspaceRequest{}, token))
		if err != nil {
			t.Fatal(err)
		}
		defer workspace.Close()
		if snapshot := receiveStream(t, workspace).GetSnapshot(); snapshot == nil || len(snapshot.GetSidebar().GetGroups()) != 0 {
			t.Fatalf("initial workspace: %v", snapshot)
		}
		done := make(chan struct{})
		go func() {
			defer close(done)
			app.Agents.Workers.Run(ctx)
		}()
		defer func() {
			cancel()
			<-done
		}()

		requests := 0
		send := func(action string, fields map[string]any) {
			t.Helper()
			fields["tool"] = action
			raw, err := json.Marshal(fields)
			if err != nil {
				t.Fatal(err)
			}
			requests++
			_, err = client.SendClaraMessage(ctx, preferenceRequest(&v1.SendClaraMessageRequest{
				Id: clara.Msg.GetPresentation().GetId(), Text: "MANAGER_TOOL_TEST " + string(raw),
				RequestId: fmt.Sprintf("test-project-%d", requests),
			}, token))
			if err != nil {
				t.Fatalf("%s: %v", action, err)
			}
		}
		await := func(label string, matched func(*v1.ConversationWorkspaceChanges) bool) {
			t.Helper()
			for workspace.Receive() {
				if event := workspace.Msg().GetChanges(); event != nil && matched(event) {
					return
				}
			}
			t.Fatalf("workspace did not receive %s: %v", label, workspace.Err())
		}

		send("clara__project__make", map[string]any{"project": map[string]string{"title": "\u4ea4\u4ed8"}})
		var first *v1.SidebarGroup
		var version int64
		await("\u9879\u76ee\u521b\u5efa", func(change *v1.ConversationWorkspaceChanges) bool {
			sidebar := change.GetSidebar()
			if len(sidebar.GetGroups()) != 1 {
				return false
			}
			first, version = sidebar.Groups[0], sidebar.Version
			return true
		})
		if first.Title != "\u4ea4\u4ed8" || first.FolderPath != "/\u4ea4\u4ed8" {
			t.Fatalf("unexpected project: %v", first)
		}
		send("clara__project__configure", map[string]any{"project_id": first.Id, "project": map[string]any{"title": "\u91cc\u7a0b\u7891", "pinned": true}})
		await("\u9879\u76ee\u8bbe\u7f6e", func(change *v1.ConversationWorkspaceChanges) bool {
			sidebar := change.GetSidebar()
			if len(sidebar.GetGroups()) != 1 || sidebar.Groups[0].Title != "\u91cc\u7a0b\u7891" || !sidebar.Groups[0].GetPinned() {
				return false
			}
			version = sidebar.Version
			return true
		})

		secondFolder := projectFolderFixture(t, db, "one", "/\u5f85\u529e")
		second, err := client.PutSidebarGroup(ctx, preferenceRequest(&v1.PutSidebarGroupRequest{
			Version: version, Group: &v1.SidebarGroup{Title: "\u5f85\u529e", FolderEntryId: secondFolder},
		}, token))
		if err != nil {
			t.Fatal(err)
		}
		secondID := second.Msg.Sidebar.Groups[1].Id
		send("clara__session__make", map[string]any{"project_id": first.Id, "title": "\u53d1\u5e03\u6e05\u5355"})
		var chatID string
		await("\u9879\u76ee\u5bf9\u8bdd\u521b\u5efa", func(change *v1.ConversationWorkspaceChanges) bool {
			for _, row := range change.Upserts {
				chat := row.GetConversation()
				if chat.GetTitle() == "\u53d1\u5e03\u6e05\u5355" && chat.GetGroupId() == first.Id {
					chatID = chat.Id
					return true
				}
			}
			return false
		})
		move := func(target string) {
			t.Helper()
			send("clara__project__move", map[string]any{"id": chatID, "project_id": target})
			await("\u5bf9\u8bdd\u79fb\u52a8", func(change *v1.ConversationWorkspaceChanges) bool {
				return slices.ContainsFunc(change.Upserts, func(row *v1.ConversationWorkspaceEntry) bool {
					return row.GetConversation().GetId() == chatID && row.GetConversation().GetGroupId() == target
				})
			})
		}
		move(secondID)
		move("")
		move(first.Id)

		send("clara__project__remove", map[string]any{"project_id": first.Id})
		await("\u9879\u76ee\u5220\u9664\u548c\u5bf9\u8bdd\u4fdd\u7559", func(change *v1.ConversationWorkspaceChanges) bool {
			groups := change.GetSidebar().GetGroups()
			return len(groups) == 1 && groups[0].GetId() == secondID &&
				slices.ContainsFunc(change.Upserts, func(row *v1.ConversationWorkspaceEntry) bool {
					return row.GetConversation().GetId() == chatID && row.GetConversation().GetGroupId() == ""
				})
		})
		if _, err := app.Blobs.Scope(blob.Space).Stat(ctx, "one", "/\u4ea4\u4ed8"); err != nil {
			t.Fatalf("deleting the project removed its working folder: %v", err)
		}
	})
}
