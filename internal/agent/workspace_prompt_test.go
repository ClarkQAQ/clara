package agent

import (
	"encoding/base64"
	"strings"
	"testing"

	"clara/internal/agentfs"
	"clara/internal/device"
	"clara/internal/secret"
	"clara/pkg/core/prompt"
	"clara/pkg/model"
)

func TestLibraryCreationPrompt(t *testing.T) {
	for _, test := range []struct {
		name      string
		role      agentRole
		mode      prompt.Mode
		temporary bool
		writable  bool
	}{
		{"ordinary", codingRole, prompt.Execute, false, true},
		{"personal", residentRole, prompt.Execute, false, true},
		{"general", generalRole, prompt.Execute, false, true},
		{"temporary", codingRole, prompt.Execute, true, true},
		{"plan", codingRole, prompt.Plan, false, false},
		{"researcher", researcherRole, prompt.Execute, false, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			j := job{temporary: test.temporary}
			files := agentfs.Files{WorkspaceOptions: j.workspaceOptions()}
			items := files.Tools().All()
			p, err := assemblePrompt(j, test.role, test.mode, newPromptToolSet(items), items, nil, false, false)
			if err != nil {
				t.Fatal(err)
			}
			access := knowledgeAccess{enabled: true, writable: test.writable}
			if err := new(Service).appendKnowledgePrompt(t.Context(), j, &p, access); err != nil {
				t.Fatal(err)
			}
			messages, _, err := p.prepareWindow([]model.Message{model.NewUserMessage("Create a library entry")}, prompt.Window{})
			if err != nil {
				t.Fatal(err)
			}
			policy := requireDeveloperPrefix(t, model.Call{Prompt: messages})
			for _, kind := range []string{"page", "skill", "memory"} {
				want := test.writable && (!test.temporary || kind != "memory")
				if strings.Contains(policy, "type: "+kind) != want {
					t.Errorf("creation guidance for %s, want present = %v", kind, want)
				}
			}
			if test.writable {
				requirePromptText(t, policy, "<title>.md", "<skill>/SKILL.md", "/shared")
				if strings.Contains(policy, "entry_kind") || strings.Contains(policy, `kind="`) {
					t.Error("legacy resource kinds in policy")
				}
			}
		})
	}
}

func TestWorkspacePromptOnlyIncludesAuthorizedDeviceAliases(t *testing.T) {
	ctx := t.Context()
	s := testService(t)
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
			conversation, err := s.Create(ctx, "one", "Environment test", test.resident)
			if err != nil {
				t.Fatal(err)
			}
			if test.plan {
				if err := s.SetPlanMode(ctx, "one", conversation.ID, true); err != nil {
					t.Fatal(err)
				}
			}
			request := func(input string) model.Call {
				t.Helper()
				submitTest(t, s, conversation.ID, input, "steer")
				language := &capturedPromptModel{}
				s.Model = language
				j := nextJob(t, s, conversation.ID)
				var err error
				if test.resident {
					err = s.execute(ctx, j, s.Clara.stream, s.Clara.checkReply)
				} else {
					err = s.run(ctx, j)
				}
				if err != nil || len(language.calls) == 0 {
					t.Fatalf("missing model request: %v", err)
				}
				return language.calls[0]
			}
			call := request("Which workspace is active?")
			policy := requireDeveloperPrefix(t, call)
			workspace := promptLayerText(call, model.MessageRoleUser)
			all := policy + workspace
			for _, hidden := range []string{address, username, fingerprint, "disabled-fixture", "foreign-fixture", "command -v"} {
				if strings.Contains(all, hidden) {
					t.Errorf("unexpected prompt content %q", hidden)
				}
			}
			requirePromptText(t, workspace, "<root>sftp://enabled-fixture/</root>")
			requirePromptText(t, workspace, "<root>sftp://unpinned-fixture/</root>")
			requirePromptText(t, policy, "tools.pwd(", "sftp://DEVICE/path")
			for _, item := range call.Tools {
				if item.GetName() == "bash" {
					command := item.(model.FunctionTool).Description
					requirePromptText(t, command, "BusyBox-style", "which NAME", "Exit N", "/outputs/report.txt", "temporary shell mounts", "sftp://DEVICE/path")
					if strings.Contains(policy, command) {
						t.Error("developer policy duplicated the entire bash definition")
					}
				}
			}
			if test.plan {
				if strings.Contains(policy, "saved host fingerprint") || strings.Contains(policy, "copy({") {
					t.Fatal("planning advertised a stale connection requirement or file transfer instructions")
				}
			} else {
				requirePromptText(t, policy, "copy({")
				attachment := "file_send"
				if test.resident {
					attachment = "message_send attachments"
				}
				requirePromptText(t, policy, "local:///outputs/result.txt in "+attachment)
			}
			if err := s.Devices.SetEnabled(ctx, "one", "enabled-fixture", false); err != nil {
				t.Fatal(err)
			}
			const remote = "sftp://unpinned-fixture/work"
			if err := s.DB.Conversation.UpdateOneID(conversation.ID).SetCwd(remote).Exec(ctx); err != nil {
				t.Fatal(err)
			}
			next := request("Which devices are still available?")
			requirePromptText(t, promptLayerText(next, model.MessageRoleUser), "<cwd>"+remote+"</cwd>")
			if strings.Contains(promptLayerText(next, model.MessageRoleUser), "sftp://enabled-fixture/") {
				t.Fatal("a prior prompt window replayed the revoked device alias")
			}
			s.Devices.SetSSHEnabled(false)
			closed := request("What are my workspace options?")
			requireNoSSHWorkspace(t, closed)
			if test.plan {
				requirePromptText(t, promptLayerText(closed, model.MessageRoleDeveloper)+promptLayerText(closed, model.MessageRoleUser), "# Plan Mode")
			}
			requirePromptText(t, promptLayerText(closed, model.MessageRoleUser), agentfs.ErrWorkspaceUnavailable.Error())
			if saved, err := s.Get(ctx, "one", conversation.ID); err != nil || saved.Cwd != remote {
				t.Fatalf("closing access changed the saved directory: %+v, %v", saved, err)
			}
		})
	}
}

func requireNoSSHWorkspace(t *testing.T, call model.Call) {
	t.Helper()
	text := promptLayerText(call, model.MessageRoleDeveloper) + promptLayerText(call, model.MessageRoleSystem) +
		promptLayerText(call, model.MessageRoleUser) + promptJSON(call.Tools)
	for _, hidden := range []string{"ssh://", "sftp", "SSH", "SFTP", "enabled-fixture", "unpinned-fixture"} {
		if strings.Contains(text, hidden) {
			t.Errorf("disabled workspace exposed %q", hidden)
		}
	}
	requirePromptText(t, text, "device://ID/path")
}

func TestWorkspaceAccessChangesDuringRun(t *testing.T) {
	ctx := t.Context()
	s := testService(t)
	s.Devices = &device.Service{DB: s.DB}
	for _, role := range []agentRole{generalRole, verifierRole, residentRole} {
		t.Run(string(role), func(t *testing.T) {
			chat, err := s.Create(ctx, "one", "Workspace", role == residentRole)
			if err != nil {
				t.Fatal(err)
			}
			j := job{account: "one", conversation: chat.ID, kind: string(chat.Kind), cwd: "ssh://old-host/path"}
			if role == residentRole {
				j.tick = new(tickResidentResult)
			}
			s.Devices.SetSSHEnabled(true)
			files, tools := s.shellWorkspace(j, j.cwd, false)
			for _, enabled := range []bool{true, false, true} {
				s.Devices.SetSSHEnabled(enabled)
				p, err := s.modelPrompt(ctx, j, role, files.CwdSource(), tools, nil)
				if err != nil {
					t.Fatal(err)
				}
				text := p.base + promptJSON(p.fragments) + promptJSON(p.scope.PromptDefinitions(p.tools))
				for _, marker := range []string{"ssh://old-host/path", "sftp://DEVICE/path"} {
					if strings.Contains(text, marker) != enabled {
						t.Errorf("enabled=%v: unexpected visibility of %s", enabled, marker)
					}
				}
				if !enabled {
					requirePromptText(t, text, "device://ID/path", agentfs.ErrWorkspaceUnavailable.Error())
				}
			}
		})
	}
}
