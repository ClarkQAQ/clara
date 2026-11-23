package agent

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"clara-cloud/ent"
	"clara-cloud/internal/blob"
	"clara-code/pkg/model"
	"clara-code/pkg/tool"
	"clara-code/pkg/util/id"
)

func TestManagerProjectConversationWorkflow(t *testing.T) {
	s := testService(t)
	ctx := t.Context()
	call := projectToolFixture(t, s)
	createInput := map[string]any{"action": "create_project", "project": map[string]any{"title": "\u5de5\u4f5c", "icon": "code"}}
	project := projectToolValue[managedProjectChange](t, call("create-project", createInput))
	if project.Project.ID == "" || project.Project.Title != "\u5de5\u4f5c" || project.Project.Icon != "code" || project.Project.FolderEntryID == "" || project.Project.FolderPath == "" {
		t.Fatalf("created project = %+v", project)
	}
	if retry := projectToolValue[managedProjectChange](t, call("create-project", createInput)); retry.Project.ID != project.Project.ID {
		t.Fatalf("retry created a second project: %+v", retry)
	}
	folder, err := s.Blobs.Stat(ctx, "one", project.Project.FolderPath)
	if err != nil || !folder.Mode.IsDir() || folder.ID != project.Project.FolderEntryID {
		t.Fatalf("project folder = %+v, %v", folder, err)
	}

	projectID := project.Project.ID
	edit := projectToolValue[managedProjectChange](t, call("", map[string]any{
		"action": "update_project", "project_id": projectID,
		"project": map[string]any{"title": "\u7814\u53d1", "pinned": true, "collapsed": true, "color": "#234567"},
	}))
	if edit.Project.Title != "\u7814\u53d1" || !edit.Project.Pinned || !edit.Project.Collapsed || edit.Project.Color != "#234567" || edit.Project.Icon != "code" || edit.Project.FolderEntryID != folder.ID {
		t.Fatalf("edited project = %+v", edit)
	}
	chatInput := map[string]any{"action": "create", "title": "\u9879\u76ee\u5bf9\u8bdd", "project_id": projectID}
	inside := projectToolValue[ent.Conversation](t, call("create-chat", chatInput))
	if retry := projectToolValue[ent.Conversation](t, call("create-chat", chatInput)); retry.ID != inside.ID {
		t.Fatalf("retry created a second chat: %+v", retry)
	}
	outside := ordinaryTest(t, s)
	list := func(projectID string) []string {
		rows := projectToolValue[[]*ent.Conversation](t, call("", map[string]any{
			"action": "list", "project_id": projectID, "archived": false, "sort": "manual",
		}))
		ids := make([]string, 0, len(rows))
		for _, row := range rows {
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

	move := map[string]any{"action": "move", "id": outside.ID, "project_id": projectID}
	if _, err := s.SetLocked(ctx, "one", outside.ID, true); err != nil {
		t.Fatal(err)
	}
	if result := call("", move); !result.IsError || result.Content != ErrLocked.Error() {
		t.Fatalf("locked chat move = %+v", result)
	}
	if _, err := s.SetLocked(ctx, "one", outside.ID, false); err != nil {
		t.Fatal(err)
	}
	projectToolValue[ProjectSidebar](t, call("", move))
	order := []string{inside.ID, outside.ID}
	state := projectToolValue[ProjectSidebar](t, call("", map[string]any{"action": "list_projects"}))
	reorder := map[string]any{"action": "reorder_sidebar", "conversation_ids": order, "sort": "manual"}
	if result := call("", reorder); !result.IsError || !strings.Contains(result.Content, "sidebar_version") {
		t.Fatalf("reorder without version = %+v", result)
	}
	reorder["sidebar_version"] = state.Version
	projectToolValue[ProjectSidebar](t, call("", reorder))
	if got := list(projectID); !reflect.DeepEqual(got, order) {
		t.Fatalf("manual order = %v, want %v", got, order)
	}
	if result := call("", reorder); !result.IsError {
		t.Fatalf("stale reorder = %+v", result)
	}
	if result := call("", map[string]any{"action": "move", "id": outside.ID}); !result.IsError {
		t.Fatalf("move with omitted destination = %+v", result)
	}
	projectToolValue[ProjectSidebar](t, call("", map[string]any{"action": "move", "id": outside.ID, "project_id": ""}))
	if got := list(""); !reflect.DeepEqual(got, []string{outside.ID}) {
		t.Fatalf("unassigned chats after move = %v", got)
	}
	final := projectToolValue[ProjectSidebar](t, call("", map[string]any{"action": "delete_project", "project_id": projectID}))
	if len(final.Projects) != 0 || len(list("")) != 2 {
		t.Fatalf("project deletion discarded chats or kept the project: %+v", final)
	}
	if _, err := s.Blobs.Stat(ctx, "one", project.Project.FolderPath); err != nil {
		t.Fatalf("project deletion discarded its directory: %v", err)
	}
}

func TestManagerProjectInstructionsAndAccountScope(t *testing.T) {
	s := testService(t)
	ctx := t.Context()
	call := projectToolFixture(t, s)
	project := testProject(t, s, "rules")
	get := map[string]any{"action": "get_project_instructions", "project_id": project.ID}
	initial := projectToolValue[managedProjectInstructions](t, call("", get))
	if initial.Instructions != "project-instruction-fixture" || initial.Revision == "" {
		t.Fatalf("initial project instructions = %+v", initial)
	}
	write := map[string]any{"action": "set_project_instructions", "project_id": project.ID, "instructions": ""}
	if result := call("", write); !result.IsError {
		t.Fatalf("unversioned instructions write = %+v", result)
	}
	write["revision"] = initial.Revision
	cleared := projectToolValue[managedProjectInstructions](t, call("", write))
	if read := projectToolValue[managedProjectInstructions](t, call("", get)); read.Instructions != "" || read.Revision != cleared.Revision || read.Revision == initial.Revision {
		t.Fatalf("cleared project instructions = %+v", read)
	}
	if result := call("", write); !result.IsError || result.Content != blob.ErrVersionConflict.Error() {
		t.Fatalf("stale instructions write = %+v", result)
	}

	if err := s.Blobs.Mkdir(ctx, "two", "/private", 0755, false); err != nil {
		t.Fatal(err)
	}
	foreignFolder, err := s.Blobs.Stat(ctx, "two", "/private")
	if err != nil {
		t.Fatal(err)
	}
	foreignTitle := "\u5176\u4ed6\u8d26\u53f7\u7684\u9879\u76ee"
	_, foreignProject, err := s.PutProject(ctx, "two", "", nil, ProjectPatch{Title: &foreignTitle, FolderEntryID: &foreignFolder.ID})
	if err != nil {
		t.Fatal(err)
	}
	visible := projectToolValue[ProjectSidebar](t, call("", map[string]any{"action": "list_projects"}))
	if len(visible.Projects) != 1 || visible.Projects[0].ID != project.ID {
		t.Fatalf("projects crossed account boundary: %+v", visible)
	}
	if result := call("", map[string]any{"action": "get_project_instructions", "project_id": foreignProject.ID}); !result.IsError {
		t.Fatalf("read a foreign project's instructions: %+v", result)
	}
	if result := call("", map[string]any{
		"action": "create_project", "project": map[string]any{"title": "\u5916\u90e8\u76ee\u5f55", "folder_entry_id": foreignFolder.ID},
	}); !result.IsError {
		t.Fatalf("create with a foreign folder = %+v", result)
	}
	if got := projectToolValue[ProjectSidebar](t, call("", map[string]any{"action": "list_projects"})); !reflect.DeepEqual(got, visible) {
		t.Fatalf("failed foreign project creation changed sidebar: %+v", got)
	}
}

func projectToolFixture(t *testing.T, s *Service) func(string, map[string]any) tool.Result {
	t.Helper()
	j, _ := supervisorTest(t, s)
	manager := s.manageTool(j)
	return func(key string, value map[string]any) tool.Result {
		t.Helper()
		if key == "" {
			key = id.New("call")
		}
		body, err := json.Marshal(value)
		if err != nil {
			t.Fatal(err)
		}
		result, err := manager.Run(t.Context(), model.ToolCall{ID: key, Name: "manage_conversations", Input: string(body)})
		if err != nil {
			t.Fatal(err)
		}
		return result
	}
}

func projectToolValue[T any](t *testing.T, result tool.Result) T {
	t.Helper()
	var value T
	if result.IsError {
		t.Fatalf("tool returned error: %s", result.Content)
	}
	if err := json.Unmarshal([]byte(result.Content), &value); err != nil {
		t.Fatalf("decode tool result %q: %v", result.Content, err)
	}
	return value
}
