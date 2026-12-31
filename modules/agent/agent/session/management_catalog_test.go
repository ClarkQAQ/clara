package session_test

import (
	"strings"
	"testing"

	projecttools "clara/internal/selected/agent/agent/project"
	"clara/internal/selected/agent/cloud/agenttest"
	chats "clara/internal/selected/chat/cloud"
	chatsearch "clara/internal/selected/chat/cloud/search"
	turnstate "clara/internal/selected/chat/cloud/turn"
	"clara/pkg/core"
	"clara/pkg/model"
	"clara/pkg/tool"
	"clara/pkg/util/id"
)

func TestPersonalManagementCatalog(t *testing.T) {
	s := agenttest.New(t)
	j, _ := agenttest.SupervisorTest(t, s)
	items := s.Tools.Management(j)
	if len(items) != 16 || items[0].Info().Name != "clara__session__list" {
		t.Fatal("incomplete personal Agent management catalog")
	}
	for _, item := range items {
		info := item.Info()
		if core.ScriptNamespace(info.Name) != "clara__"+core.ToolGroup(info.Name) {
			t.Fatalf("unexpected management tool or namespace for %s", info.Name)
		}
		for field, schema := range info.Parameters {
			if schema == nil || field == "action" {
				t.Fatalf("%s has an invalid field %s", info.Name, field)
			}
		}
		if info.Name == "clara__session__send" && (info.Parameters["queue_action"] == nil || info.Parameters["queue_version"] == nil) {
			t.Fatal("missing paused queue controls")
		}
	}
	for _, item := range items {
		info := item.Info()
		if info.Name != "clara__project__make" {
			continue
		}
		if info.Parameters["sidebar_version"] == nil {
			t.Fatal("missing sidebar version")
		}
		call := model.ToolCall{ID: id.New("call"), Name: info.Name, Input: `{"project":{"title":"New project"}}`}
		var previous string
		for range 2 {
			result, err := item.Run(t.Context(), call)
			if err != nil {
				t.Fatal(err)
			}
			project := agenttest.ProjectToolValue[projecttools.ManagedProjectChange](t, result).Project
			if project.Title != "New project" || project.ID == "" || previous != "" && previous != project.ID {
				t.Fatalf("unexpected project: %+v", project)
			}
			previous = project.ID
		}
		return
	}
	t.Fatal("project tools missing")
}

func TestOrdinarySessionCatalog(t *testing.T) {
	s := agenttest.New(t)
	source, target := agenttest.OrdinaryTest(t, s), agenttest.OrdinaryTest(t, s)
	j := turnstate.Job{
		Identity: turnstate.Identity{Kind: "ordinary", Account: "one", Conversation: source.ID, Turn: id.New("turn")},
	}
	items := s.Tools.Management(j)
	read := func(op string, in any) tool.Result {
		t.Helper()
		return agenttest.InvokeCatalog(t, items, "clara__session__"+op, op, in)
	}
	if result := read("send", map[string]any{"id": target.ID, "mode": "steer", "text": "test", "queue_action": "clear", "queue_version": 0}); !result.IsError || !strings.Contains(result.Content, "queue_action") {
		t.Fatalf("ordinary session offered a personal queue action: %s", result.Content)
	}
	page := agenttest.ProjectToolValue[chatsearch.ConversationSearchPage](t, read("list", map[string]any{"query": target.Title, "sort": "manual"}))
	if len(page.Conversations) != 1 || page.Conversations[0].ID != target.ID {
		t.Fatal(page)
	}
	if result := read("configure", map[string]any{"id": target.ID, "pinned": true}); !result.IsError {
		t.Fatal(result)
	}
	agenttest.ProjectToolValue[map[string]any](t, read("configure", map[string]string{"id": target.ID, "cwd": "local:///mnt/test"}))
	result := read("config", map[string]string{"id": target.ID})
	if result.IsError || !strings.Contains(result.Content, "local:///mnt/test") {
		t.Fatal(result)
	}
	receipt := agenttest.ProjectToolValue[chats.DispatchReceipt](t, read("send", map[string]string{"id": target.ID, "text": "Check this assignment"}))
	if receipt.TurnID == "" || receipt.MessageID == "" {
		t.Fatal(receipt)
	}
	s.Execution.Run(t.Context(), agenttest.NextJob(t, s, target.ID))
	result = read("answer", map[string]string{"id": target.ID})
	if result.IsError || !strings.Contains(result.Content, "Check this assignment") || !strings.Contains(result.Content, source.ID) {
		t.Fatal(result)
	}
	agenttest.SubmitTest(t, s, target.ID, "direct user input", "steer")
	if err := s.Execution.Run(t.Context(), agenttest.NextJob(t, s, target.ID)); err != nil {
		t.Fatal(err)
	}
	if result := read("answer", map[string]string{"id": target.ID}); !strings.Contains(result.Content, `"source":"user"`) {
		t.Fatal(result)
	}
	projects := agenttest.InvokeCatalog(t, items, "clara__project__make", "project", map[string]any{"project": map[string]string{"title": "Created by ordinary session"}})
	if name := agenttest.ProjectToolValue[projecttools.ManagedProjectChange](t, projects).Project.Title; name != "Created by ordinary session" {
		t.Fatal(name)
	}
}

func TestOrdinaryProjectLinksLibraryDirectory(t *testing.T) {
	s := agenttest.New(t)
	j := turnstate.Job{
		Identity: turnstate.Identity{Kind: "ordinary", Account: "one", Conversation: agenttest.OrdinaryTest(t, s).ID, Turn: id.New("turn")},
	}
	items, _ := s.Tools.Assemble(j)
	var folder string
	for _, op := range []string{"mkdir", "stat"} {
		entry := agenttest.ProjectToolValue[struct{ ID string }](t, agenttest.InvokeCatalog(t, items, "clara__library__"+op, op, map[string]string{"path": "local:///mnt/Linked"}))
		if entry.ID == "" || folder != "" && entry.ID != folder {
			t.Fatalf("unexpected library directory id %q on %s", entry.ID, op)
		}
		folder = entry.ID
	}
	result := agenttest.InvokeCatalog(t, items, "clara__project__make", "make", map[string]any{"project": map[string]string{"title": "Test", "folder_entry_id": folder}})
	if linked := agenttest.ProjectToolValue[projecttools.ManagedProjectChange](t, result).Project; linked.FolderEntryID != folder {
		t.Fatal(linked)
	}
}
