package project_test

import (
	"errors"
	"reflect"
	"strings"
	"testing"

	ent "clara/ent/cloud"
	projecttools "clara/internal/selected/agent/agent/project"
	"clara/internal/selected/agent/cloud/agenttest"
	"clara/internal/selected/chat/cloud/host"
	"clara/internal/selected/chat/cloud/projects"
	chatsearch "clara/internal/selected/chat/cloud/search"
	"clara/internal/selected/storage/cloud"
)

func TestManagerProjectConversationWorkflow(t *testing.T) {
	s := agenttest.New(t)
	ctx := t.Context()
	call := agenttest.ProjectToolFixture(t, s)
	createInput := map[string]any{"tool": "clara__project__make", "project": map[string]any{"title": "\u5de5\u4f5c", "icon": "code"}}
	project := agenttest.ProjectToolValue[projecttools.ManagedProjectChange](t, call("create-project", createInput))
	if project.Project.ID == "" || project.Project.Title != "\u5de5\u4f5c" || project.Project.Icon != "code" || project.Project.FolderEntryID == "" || project.Project.FolderPath == "" {
		t.Fatalf("created project = %+v", project)
	}
	if retry := agenttest.ProjectToolValue[projecttools.ManagedProjectChange](t, call("create-project", createInput)); retry.Project.ID != project.Project.ID {
		t.Fatalf("retry created a second project: %+v", retry)
	}
	folder, err := s.Blobs.Stat(ctx, "one", project.Project.FolderPath)
	if err != nil || !folder.Mode.IsDir() || folder.ID != project.Project.FolderEntryID {
		t.Fatalf("project folder = %+v, %v", folder, err)
	}

	projectID := project.Project.ID
	edit := agenttest.ProjectToolValue[projecttools.ManagedProjectChange](t, call("", map[string]any{
		"tool": "clara__project__configure", "project_id": projectID,
		"project": map[string]any{"title": "\u7814\u53d1", "pinned": true, "collapsed": true, "color": "#234567"},
	}))
	if edit.Project.Title != "\u7814\u53d1" || !edit.Project.Pinned || !edit.Project.Collapsed || edit.Project.Color != "#234567" || edit.Project.Icon != "code" || edit.Project.FolderEntryID != folder.ID {
		t.Fatalf("edited project = %+v", edit)
	}
	chatInput := map[string]any{"tool": "clara__session__make", "title": "\u9879\u76ee\u5bf9\u8bdd", "project_id": projectID}
	inside := agenttest.ProjectToolValue[ent.Conversation](t, call("create-chat", chatInput))
	if retry := agenttest.ProjectToolValue[ent.Conversation](t, call("create-chat", chatInput)); retry.ID != inside.ID {
		t.Fatalf("retry created a second chat: %+v", retry)
	}
	outside := agenttest.OrdinaryTest(t, s)
	list := func(projectID string) []string {
		page := agenttest.ProjectToolValue[chatsearch.ConversationSearchPage](t, call("", map[string]any{
			"tool": "clara__session__list", "project_id": projectID, "archived": false, "sort": "manual",
		}))
		ids := make([]string, 0, len(page.Conversations))
		for _, row := range page.Conversations {
			ids = append(ids, row.ID)
		}
		return ids
	}
	if got := list(projectID); !reflect.DeepEqual(got, []string{inside.ID}) {
		t.Fatalf("project chats = %v", got)
	}
	if got := list(""); !reflect.DeepEqual(got, []string{outside.ID}) {
		t.Fatalf("unassigned chats = %v", got)
	}

	move := map[string]any{"tool": "clara__project__move", "id": outside.ID, "project_id": projectID}
	if _, err := s.Conversations.SetLocked(ctx, "one", outside.ID, true); err != nil {
		t.Fatal(err)
	}
	if result := call("", move); !result.IsError || result.Content != host.ErrLocked.Error() {
		t.Fatalf("locked chat move = %+v", result)
	}
	if _, err := s.Conversations.SetLocked(ctx, "one", outside.ID, false); err != nil {
		t.Fatal(err)
	}
	agenttest.ProjectToolValue[projects.ProjectSidebar](t, call("", move))
	order := []string{inside.ID, outside.ID}
	state := agenttest.ProjectToolValue[projects.ProjectSidebar](t, call("", map[string]any{"tool": "clara__project__list"}))
	reorder := map[string]any{"tool": "clara__project__reorder", "conversation_ids": order, "sort": "manual"}
	if result := call("", reorder); !result.IsError || !strings.Contains(result.Content, "sidebar_version") {
		t.Fatalf("reorder without version = %+v", result)
	}
	reorder["sidebar_version"] = state.Version
	agenttest.ProjectToolValue[projects.ProjectSidebar](t, call("", reorder))
	if got := list(projectID); !reflect.DeepEqual(got, order) {
		t.Fatalf("manual order = %v, want %v", got, order)
	}
	if result := call("", reorder); !result.IsError {
		t.Fatalf("stale reorder = %+v", result)
	}
	if result := call("", map[string]any{"tool": "clara__project__move", "id": outside.ID}); !result.IsError {
		t.Fatalf("move with omitted destination = %+v", result)
	}
	agenttest.ProjectToolValue[projects.ProjectSidebar](t, call("", map[string]any{"tool": "clara__project__move", "id": outside.ID, "project_id": ""}))
	if got := list(""); !reflect.DeepEqual(got, []string{outside.ID}) {
		t.Fatalf("unassigned chats after move = %v", got)
	}
	final := agenttest.ProjectToolValue[projects.ProjectSidebar](t, call("", map[string]any{"tool": "clara__project__remove", "project_id": projectID}))
	if len(final.Projects) != 0 || len(list("")) != 2 {
		t.Fatalf("project deletion discarded chats or kept the project: %+v", final)
	}
	if _, err := s.Blobs.Stat(ctx, "one", project.Project.FolderPath); err != nil {
		t.Fatalf("project deletion discarded its directory: %v", err)
	}
}

func TestManagerProjectInstructionsAndAccountScope(t *testing.T) {
	s := agenttest.New(t)
	ctx := t.Context()
	call := agenttest.ProjectToolFixture(t, s)
	project := agenttest.TestProject(t, s, "rules")
	name, err := blob.ProjectInstructionsFile(ctx, s.DB.Client, "one", project.ID)
	if err != nil {
		t.Fatal(err)
	}
	files := s.Blobs.Scope(blob.Space)
	initial, revision, err := files.ReadVersion(ctx, "one", name)
	if err != nil || string(initial) != "project-instruction-fixture" || revision == "" {
		t.Fatal(err, string(initial))
	}
	write := func() (string, error) {
		return files.WriteStream(blob.WithProjectInstructions(ctx, project.ID, name), "one", name, strings.NewReader(""), 0600, false, true, revision)
	}
	cleared, err := write()
	if err != nil {
		t.Fatal(err)
	}
	if text, ver, err := files.ReadVersion(ctx, "one", name); err != nil || len(text) != 0 || ver != cleared || ver == revision {
		t.Fatalf("cleared instructions: %s %v", text, err)
	}
	if _, err := write(); !errors.Is(err, blob.ErrVersionConflict) {
		t.Fatalf("stale instructions write: %v", err)
	}
	if err := s.Blobs.Mkdir(ctx, "two", "/private", 0755, false); err != nil {
		t.Fatal(err)
	}
	foreignFolder, err := s.Blobs.Stat(ctx, "two", "/private")
	if err != nil {
		t.Fatal(err)
	}
	foreignTitle := "\u5176\u4ed6\u8d26\u53f7\u7684\u9879\u76ee"
	_, foreignProject, err := s.Projects.Put(ctx, "two", "", nil, projects.ProjectPatch{Title: &foreignTitle, FolderEntryID: &foreignFolder.ID})
	if err != nil {
		t.Fatal(err)
	}
	visible := agenttest.ProjectToolValue[projects.ProjectSidebar](t, call("", map[string]any{"tool": "clara__project__list"}))
	if len(visible.Projects) != 1 || visible.Projects[0].ID != project.ID {
		t.Fatalf("projects crossed account boundary: %+v", visible)
	}
	if _, err := blob.ProjectInstructionsFile(ctx, s.DB.Client, "one", foreignProject.ID); err == nil {
		t.Fatal("read a foreign project's instructions")
	}
	if result := call("", map[string]any{
		"tool": "clara__project__make", "project": map[string]any{"title": "\u5916\u90e8\u76ee\u5f55", "folder_entry_id": foreignFolder.ID},
	}); !result.IsError {
		t.Fatalf("create with a foreign folder = %+v", result)
	}
	if got := agenttest.ProjectToolValue[projects.ProjectSidebar](t, call("", map[string]any{"tool": "clara__project__list"})); !reflect.DeepEqual(got, visible) {
		t.Fatalf("failed foreign project creation changed sidebar: %+v", got)
	}
}
