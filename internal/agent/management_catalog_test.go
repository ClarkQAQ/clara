package agent

import (
	"testing"

	"clara/pkg/core"
	"clara/pkg/model"
	"clara/pkg/util/id"
)

func TestPersonalManagementCatalog(t *testing.T) {
	s := testService(t)
	j, _ := supervisorTest(t, s)
	items := managementCatalog(s.manageTool(j))
	if len(items) != len(managementActions)+1 || items[0].Info().Name != "manage_conversations" {
		t.Fatal("incomplete personal Agent management catalog")
	}
	for i, item := range items[1:] {
		info := item.Info()
		if info.Name != managementActions[i].name || core.ScriptNamespace(info.Name) != "clara__"+core.ToolGroup(info.Name) {
			t.Fatalf("unexpected management tool or namespace for %s", info.Name)
		}
		for field, schema := range info.Parameters {
			if schema == nil || field == "action" {
				t.Fatalf("%s has an invalid field %s", info.Name, field)
			}
		}
		if info.Name == "clara__agent_to_agent__send" && (info.Parameters["queue_action"] == nil || info.Parameters["queue_version"] == nil) {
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
			project := projectToolValue[managedProjectChange](t, result).Project
			if project.Title != "New project" || project.ID == "" || previous != "" && previous != project.ID {
				t.Fatalf("unexpected project: %+v", project)
			}
			previous = project.ID
		}
		return
	}
	t.Fatal("project tools missing")
}
