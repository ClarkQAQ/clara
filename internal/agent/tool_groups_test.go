package agent

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"clara/ent/cloud/accountpreference"
	"clara/pkg/core"
	"clara/pkg/model"
	"clara/pkg/util/id"
)

func TestCloudToolGroupInheritance(t *testing.T) {
	ctx := t.Context()
	s := testService(t)
	a, b := ordinaryTest(t, s), ordinaryTest(t, s)
	patch := func(id, value string) {
		t.Helper()
		if _, err := s.Update(ctx, "one", id, nil, nil, nil, false, json.RawMessage(`{"toolGroups":{"terminal":`+value+`}}`)); err != nil {
			t.Fatal(err)
		}
	}
	global := func(raw string) {
		t.Helper()
		if err := s.DB.AccountPreference.Update().Where(accountpreference.AccountIDEQ("one")).SetComposer([]byte(raw)).Exec(ctx); err != nil {
			t.Fatal(err)
		}
	}
	request := func() string { return id.New("inspect") }
	run := func(id string) model.Call {
		t.Helper()
		m := &capturedPromptModel{reply: func(context.Context, model.Call, int) (model.StreamResponse, error) {
			return residentTextStream("done"), nil
		}}
		s.Model = m
		submitTest(t, s, id, request(), "steer")
		if err := s.run(ctx, nextJob(t, s, id)); err != nil {
			t.Fatal(err)
		}
		return m.calls[0]
	}
	check := func(id string, want bool) {
		t.Helper()
		call := run(id)
		if promptTool(call, "clara__terminal__open") != want || strings.Contains(promptLayerText(call, model.MessageRoleDeveloper), "clara__terminal") != want || !promptTool(call, "bash") {
			t.Fatalf("effective terminal expected %t", want)
		}
	}
	check(a.ID, true)
	patch(a.ID, "true")
	global(`{"toolGroups":{"terminal":false}}`)
	check(a.ID, true)
	check(b.ID, false)
	patch(a.ID, "null")
	check(a.ID, false)
	global(`{"toolGroups":{"codemode":false,"coding":false,"subagent":false}}`)
	call := run(a.ID)
	if len(call.ScriptTools) > 0 || strings.Contains(promptLayerText(call, model.MessageRoleDeveloper), "<codemode>") {
		t.Fatal("disabled scripts remain")
	}
	for _, tool := range call.Tools {
		if tool.GetName() != "handoff" {
			t.Errorf("unexpected direct tool %s", tool.GetName())
		}
	}
	groups, err := s.effectiveToolGroups(ctx, job{account: "one", conversation: a.ID}, verifierRole)
	if err != nil || !groups.Enabled("codemode") || groups.Enabled("coding") || groups.Enabled("subagent") {
		t.Fatal(groups, err)
	}
}

func TestPersonalManagementToolGroups(t *testing.T) {
	s := testService(t)
	base := s.manageTool(job{})
	for _, op := range managementActions {
		group := core.ToolGroup(op.name)
		if core.ScriptNamespace(op.name) != "clara__"+group {
			t.Fatalf("%s does not match its tool group %s", op.name, group)
		}
		groups := core.ToolGroups{group: false}
		for _, item := range managementCatalog(base, groups) {
			if !groups.Allows(item.Info().Name) {
				t.Fatal(item.Info().Name)
			}
			if item.Info().Name == "manage_conversations" {
				resp, err := item.Run(t.Context(), model.ToolCall{Input: promptJSON(manageInput{Action: op.action})})
				if err != nil || !resp.IsError || !strings.Contains(resp.Content, "disabled") {
					t.Fatalf("%s: %+v %v", op.name, resp, err)
				}
			}
		}
	}
}

func TestPersonalProjectToolsWithoutSessionManagement(t *testing.T) {
	s := testService(t)
	j, _ := supervisorTest(t, s)
	items := managementCatalog(s.manageTool(j), core.ToolGroups{"session": false})
	for _, item := range items {
		info := item.Info()
		if info.Name == "manage_conversations" {
			t.Fatal("session tools disabled")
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
