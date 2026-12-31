package workspace_test

import (
	"context"
	"encoding/base64"
	"reflect"
	"strings"
	"testing"

	"clara/internal/secret"
	"clara/internal/selected/agent/cloud"
	"clara/internal/selected/agent/cloud/agenttest"
	"clara/internal/selected/chat/cloud/host"
	"clara/internal/selected/chat/cloud/prompting"
	"clara/internal/selected/chat/cloud/roles"
	turnstate "clara/internal/selected/chat/cloud/turn"
	"clara/internal/selected/devices/cloud"
	references "clara/internal/selected/knowledge/agent"
	"clara/internal/selected/storage/cloud/agentfs"
	"clara/internal/testutil/desktopfixture"
	"clara/pkg/core/prompt"
	"clara/pkg/model"
)

func requireStableWorkspaceCatalog(t *testing.T, before, after model.Call) {
	t.Helper()
	if !reflect.DeepEqual(before.Tools, after.Tools) || !reflect.DeepEqual(before.ScriptTools, after.ScriptTools) {
		t.Fatal("host availability changed the direct or script tool definitions")
	}
	if agenttest.RequireDeveloperPrefix(t, before) != agenttest.RequireDeveloperPrefix(t, after) {
		t.Fatal("host availability changed the leading instructions or Code Mode catalog")
	}
}

func TestCloudLocalShellGuidanceAndDispatch(t *testing.T) {
	ctx := t.Context()
	s := agenttest.New(t)
	j := turnstate.Job{
		Identity: turnstate.Identity{Kind: "ordinary", Account: "one", Conversation: agenttest.OrdinaryTest(t, s).ID},
	}
	files, tools := s.Workspace.WorkspaceTools(j, agentfs.DefaultCwd)
	shell := agenttest.KnowledgeFixtureTool(t, tools, "shell")
	result, err := shell.Run(ctx, model.ToolCall{Input: `{"command":"echo local"}`})
	if err == nil && !result.IsError {
		t.Fatalf("local shell unexpectedly ran: %+v", result)
	}
	p, err := s.Prompting.Prompt(ctx, j, roles.CodingRole, files.CwdSource(), tools, nil)
	if err != nil {
		t.Fatal(err)
	}
	history := []model.Message{model.NewUserMessage("Keep my local_commands note.")}
	old := (prompt.Environment{Shell: "obsolete sandbox"}).Fragments()
	old = append(old, prompting.DeveloperPolicy("local_commands", "obsolete program list"))
	_, window, err := (prompt.Window{}).Prepare(history, old)
	if err != nil {
		t.Fatal(err)
	}
	messages, _, err := p.PrepareWindow(history, window)
	if err != nil {
		t.Fatal(err)
	}
	text := host.PromptJSON(messages)
	if strings.Contains(text, "obsolete") {
		t.Fatal("local command guidance replayed from the saved prompt")
	}
	agenttest.RequirePromptText(t, text, "Keep my local_commands note.", "file tools only", "tools.shell")
}

func TestWorkspaceCatalogSurvivesDesktopChanges(t *testing.T) {
	s := agenttest.New(t)
	s.Devices = &device.Service{DB: s.DB}
	chat := agenttest.OrdinaryTest(t, s)
	request := func(t *testing.T, id, input string, online bool) []model.Call {
		t.Helper()
		language := &agenttest.CapturedPromptModel{Reply: func(_ context.Context, _ model.Call, step int) (model.StreamResponse, error) {
			if step == 1 {
				return agenttest.KnowledgeFixtureCall(t, "clara__subagent__spawn", map[string]any{
					"name": strings.ReplaceAll(input, " ", "_"), "role": "general", "task": "Check this workspace.", "wait": true,
				}), nil
			}
			return agenttest.ResidentTextStream("Done."), nil
		}}
		s.Model = language
		agenttest.SubmitTest(t, s, id, input, "steer")
		if err := s.Execution.Run(t.Context(), agenttest.NextJob(t, s, id)); err != nil {
			t.Fatal(err)
		}
		if len(language.Calls) != 3 {
			t.Fatalf("expected parent, worker, parent, got %d calls", len(language.Calls))
		}
		for i, call := range language.Calls[:2] {
			if !agenttest.PromptTool(call, "shell") || !agenttest.PromptTool(call, "clara__terminal__open") {
				t.Fatalf("call %d lacks shell or terminal tools", i)
			}
			user := agenttest.PromptLayerText(call, model.MessageRoleUser)
			for _, marker := range []string{"<root>device://" + agenttest.DesktopFixtureID + "/</root>", "Device fixture"} {
				if strings.Contains(user, marker) != online {
					t.Fatalf("call %d has stale device context for %q, online=%t", i, marker, online)
				}
			}
		}
		return language.Calls[:2]
	}
	initial := request(t, chat.ID, "Before connecting", false)
	check := func(t *testing.T, id, input string, online bool) {
		t.Helper()
		for i, call := range request(t, id, input, online) {
			requireStableWorkspaceCatalog(t, initial[i], call)
		}
	}
	t.Run("connected", func(t *testing.T) {
		desktopfixture.Home(t)
		desktopfixture.Connect(t, s.Devices, "one", agenttest.DesktopFixtureID)
		check(t, chat.ID, "After connecting", true)
		check(t, agenttest.OrdinaryTest(t, s).ID, "Starting online", true)
	})
	check(t, chat.ID, "After disconnecting", false)
}

func TestLibraryCreationPrompt(t *testing.T) {
	for _, test := range []struct {
		name      string
		role      roles.Role
		mode      prompt.Mode
		temporary bool
		writable  bool
	}{
		{"ordinary", roles.CodingRole, prompt.Execute, false, true},
		{"personal", roles.ResidentRole, prompt.Execute, false, true},
		{"general", roles.GeneralRole, prompt.Execute, false, true},
		{"temporary", roles.CodingRole, prompt.Execute, true, true},
		{"plan", roles.CodingRole, prompt.Plan, false, false},
		{"researcher", roles.ResearcherRole, prompt.Execute, false, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			j := turnstate.Job{Temporary: test.temporary}
			files := agentfs.Files{WorkspaceOptions: j.WorkspaceOptions()}
			items := files.Tools().All()
			p, err := prompting.AssemblePrompt(j, test.role, test.mode, prompting.NewPromptToolSet(items), items, nil, false, false)
			if err != nil {
				t.Fatal(err)
			}
			access := references.KnowledgeAccess{Enabled: true, Writable: test.writable}
			if err := new(agent.Service).Prompting.AppendKnowledgePrompt(t.Context(), j, &p, access); err != nil {
				t.Fatal(err)
			}
			messages, _, err := p.PrepareWindow([]model.Message{model.NewUserMessage("Create a library entry")}, prompt.Window{})
			if err != nil {
				t.Fatal(err)
			}
			policy := agenttest.RequireDeveloperPrefix(t, model.Call{Prompt: messages})
			for _, kind := range []string{"page", "skill", "memory"} {
				want := test.writable && (!test.temporary || kind != "memory")
				if strings.Contains(policy, "type: "+kind) != want {
					t.Errorf("creation guidance for %s, want present = %v", kind, want)
				}
			}
			if test.writable {
				agenttest.RequirePromptText(t, policy, "<title>.md", "<skill>/SKILL.md", "/shared")
				if strings.Contains(policy, "entry_kind") || strings.Contains(policy, `kind="`) {
					t.Error("legacy resource kinds in policy")
				}
			}
		})
	}
}

func TestWorkspacePromptOnlyIncludesAuthorizedDeviceAliases(t *testing.T) {
	ctx := t.Context()
	s := agenttest.New(t)
	box, err := secret.New(base64.StdEncoding.EncodeToString(make([]byte, 32)))
	if err != nil {
		t.Fatal(err)
	}
	s.Devices, err = device.New(s.DB, box)
	if err != nil {
		t.Fatal(err)
	}
	s.Devices.SetSSHEnabled(true)
	const address = "127.0.0.1:49100"
	const username = "prompt-fixture-username"
	fingerprint := "SHA256:" + base64.RawStdEncoding.EncodeToString(make([]byte, 32))
	for _, item := range []device.Config{
		{AccountID: "one", Alias: "enabled-fixture", Fingerprint: fingerprint, Enabled: true},
		{AccountID: "one", Alias: "unpinned-fixture", Enabled: true},
		{AccountID: "one", Alias: "disabled-fixture", Fingerprint: fingerprint},
		{AccountID: "two", Alias: "foreign-fixture", Fingerprint: fingerprint, Enabled: true},
	} {
		item.Address, item.Username = address, username
		if err := s.Devices.Put(ctx, item); err != nil {
			t.Fatal(err)
		}
	}
	for _, test := range []struct {
		name     string
		resident bool
		plan     bool
	}{{name: "ordinary"}, {name: "resident", resident: true}, {name: "plan", plan: true}} {
		t.Run(test.name, func(t *testing.T) {
			t.Cleanup(func() { s.Devices.SetSSHEnabled(true) })
			if err := s.Devices.SetEnabled(ctx, "one", "enabled-fixture", true); err != nil {
				t.Fatal(err)
			}
			conversation, err := s.Conversations.Create(ctx, "one", "Environment test", test.resident)
			if err != nil {
				t.Fatal(err)
			}
			if test.plan {
				if err := s.Conversations.SetPlanMode(ctx, "one", conversation.ID, true); err != nil {
					t.Fatal(err)
				}
			}
			request := func(input string) model.Call {
				t.Helper()
				agenttest.SubmitTest(t, s, conversation.ID, input, "steer")
				language := &agenttest.CapturedPromptModel{}
				s.Model = language
				j := agenttest.NextJob(t, s, conversation.ID)
				var err error
				if test.resident {
					err = s.Execution.Execute(ctx, j, s.Execution.StreamResident, s.Execution.CheckReply)
				} else {
					err = s.Execution.Run(ctx, j)
				}
				if err != nil || len(language.Calls) == 0 {
					t.Fatalf("missing model request: %v", err)
				}
				return language.Calls[0]
			}
			call := request("Which workspace is active?")
			policy := agenttest.RequireDeveloperPrefix(t, call)
			workspace := agenttest.PromptLayerText(call, model.MessageRoleUser)
			all := policy + workspace
			for _, hidden := range []string{address, username, fingerprint, "disabled-fixture", "foreign-fixture", "command -v"} {
				if strings.Contains(all, hidden) {
					t.Errorf("unexpected prompt content %q", hidden)
				}
			}
			agenttest.RequirePromptText(t, workspace, "<root>sftp://enabled-fixture/</root>")
			agenttest.RequirePromptText(t, workspace, "<root>sftp://unpinned-fixture/</root>")
			agenttest.RequirePromptText(t, policy, "clara__source__list", "shell cwd", "sftp://DEVICE/path")
			for _, item := range call.Tools {
				if item.GetName() == "shell" {
					command := item.(model.FunctionTool).Description
					agenttest.RequirePromptText(t, command, "native shell", "Exit N", "file tools only", "sftp://DEVICE/path")
					if strings.Contains(policy, command) {
						t.Error("developer policy duplicated the entire shell definition")
					}
				}
			}
			if test.plan {
				if strings.Contains(policy, "saved host fingerprint") || strings.Contains(policy, "Copy remote deliverables") {
					t.Fatal("planning advertised a stale connection requirement or file transfer instructions")
				}
			} else {
				agenttest.RequirePromptText(t, policy, "clara__transfer__copy", "local:///outputs/")
				if test.resident {
					agenttest.RequirePromptText(t, policy, "clara__message__send with file attachments")
				} else {
					agenttest.RequirePromptText(t, policy, "[Download](local:///outputs/result.txt)")
				}
			}
			if err := s.Devices.SetEnabled(ctx, "one", "enabled-fixture", false); err != nil {
				t.Fatal(err)
			}
			const remote = "sftp://unpinned-fixture/work"
			if err := s.DB.Conversation.UpdateOneID(conversation.ID).SetCwd(remote).Exec(ctx); err != nil {
				t.Fatal(err)
			}
			next := request("Which devices are still available?")
			requireStableWorkspaceCatalog(t, call, next)
			agenttest.RequirePromptText(t, agenttest.PromptLayerText(next, model.MessageRoleUser), "<cwd>"+remote+"</cwd>")
			if strings.Contains(agenttest.PromptLayerText(next, model.MessageRoleUser), "sftp://enabled-fixture/") {
				t.Fatal("a prior prompt window replayed the revoked device alias")
			}
			if err := s.Devices.SetEnabled(ctx, "one", "unpinned-fixture", false); err != nil {
				t.Fatal(err)
			}
			empty := request("Are any hosts listed now?")
			requireStableWorkspaceCatalog(t, call, empty)
			if strings.Contains(agenttest.PromptLayerText(empty, model.MessageRoleUser), "<root>sftp://") {
				t.Fatal("revoked host remained in workspace roots")
			}
			if err := s.Devices.SetEnabled(ctx, "one", "unpinned-fixture", true); err != nil {
				t.Fatal(err)
			}
			s.Devices.SetSSHEnabled(false)
			closed := request("What are my workspace options?")
			requireNoSSHWorkspace(t, closed)
			if test.plan {
				agenttest.RequirePromptText(t, agenttest.PromptLayerText(closed, model.MessageRoleDeveloper)+agenttest.PromptLayerText(closed, model.MessageRoleUser), "# Plan Mode")
			}
			agenttest.RequirePromptText(t, agenttest.PromptLayerText(closed, model.MessageRoleUser), agentfs.ErrWorkspaceUnavailable.Error())
			if saved, err := s.Conversations.Get(ctx, "one", conversation.ID); err != nil || saved.Cwd != remote {
				t.Fatalf("closing access changed the saved directory: %+v, %v", saved, err)
			}
		})
	}
}

func requireNoSSHWorkspace(t *testing.T, call model.Call) {
	t.Helper()
	text := agenttest.PromptLayerText(call, model.MessageRoleDeveloper) + agenttest.PromptLayerText(call, model.MessageRoleSystem) +
		agenttest.PromptLayerText(call, model.MessageRoleUser) + host.PromptJSON(call.Tools)
	for _, hidden := range []string{"ssh://", "sftp", "SSH", "SFTP", "enabled-fixture", "unpinned-fixture"} {
		if strings.Contains(text, hidden) {
			t.Errorf("disabled workspace exposed %q", hidden)
		}
	}
	if agenttest.PromptTool(call, "shell") {
		agenttest.RequirePromptText(t, text, "device://ID/path")
	}
}

func TestWorkspaceAccessChangesDuringRun(t *testing.T) {
	ctx := t.Context()
	s, _, _ := agenttest.SetupAgentSSHWorkspace(t, nil)
	for _, role := range []roles.Role{roles.GeneralRole, roles.VerifierRole, roles.ResidentRole} {
		t.Run(string(role), func(t *testing.T) {
			chat, err := s.Conversations.Create(ctx, "one", "Workspace", role == roles.ResidentRole)
			if err != nil {
				t.Fatal(err)
			}
			j := turnstate.Job{
				Identity: turnstate.Identity{Account: "one", Conversation: chat.ID, Kind: string(chat.Kind)},
				Cwd:      "ssh://old-host/path",
			}
			if role == roles.ResidentRole {
				j.Tick = new(turnstate.TickResidentResult)
			}
			s.Devices.SetSSHEnabled(true)
			files, tools := s.Workspace.WorkspaceTools(j, j.Cwd)
			for _, enabled := range []bool{true, false, true} {
				s.Devices.SetSSHEnabled(enabled)
				p, err := s.Prompting.Prompt(ctx, j, role, files.CwdSource(), tools, nil)
				if err != nil {
					t.Fatal(err)
				}
				text := p.Base + host.PromptJSON(p.Fragments) + host.PromptJSON(p.Scope.PromptDefinitions(p.Tools))
				for _, marker := range []string{"ssh://old-host/path", "sftp://DEVICE/path"} {
					if strings.Contains(text, marker) != enabled {
						t.Errorf("enabled=%v: unexpected visibility of %s", enabled, marker)
					}
				}
				if !enabled {
					agenttest.RequirePromptText(t, text, agentfs.ErrWorkspaceUnavailable.Error())
				}
				if !p.Has["shell"] {
					t.Error("SSH configuration changed shell registration")
				}
			}
		})
	}
}
