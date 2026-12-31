package workspace_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"image"
	"image/png"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	ent "clara/ent/cloud"
	"clara/internal/selected/agent/cloud/agenttest"
	"clara/internal/selected/chat/cloud/redaction"
	turnstate "clara/internal/selected/chat/cloud/turn"
	"clara/internal/selected/storage/cloud/agentfs"
	"clara/pkg/model"
	"clara/pkg/tool"
	plantool "clara/pkg/tool/plan"
)

func TestTopLevelAgentSSHWorkspace(t *testing.T) {
	ctx := t.Context()
	s, remoteRoot, fingerprint := agenttest.SetupAgentSSHWorkspace(t, nil)
	project := agenttest.TestProject(t, s, "ssh-workspace")
	for name, body := range map[string]string{
		"/workspace.txt": "account agent fixture\n",
		"/project-" + project.ID + "/workspace.txt": "project agent fixture\n",
	} {
		if err := s.Blobs.Write(ctx, "one", name, []byte(body), 0600, false, false); err != nil {
			t.Fatal(err)
		}
	}
	remote := func(alias, name string) string {
		return (&url.URL{Scheme: "sftp", Host: alias, Path: name}).String()
	}
	loop := []struct {
		name, localText string
		resident, plan  bool
		create          func() (*ent.Conversation, error)
	}{
		{"clara", "account agent fixture", true, false, func() (*ent.Conversation, error) { return s.Conversations.Create(ctx, "one", "", true) }},
		{"ordinary", "account agent fixture", false, false, func() (*ent.Conversation, error) { return s.Conversations.Create(ctx, "one", "", false) }},
		{"project", "project agent fixture", false, false, func() (*ent.Conversation, error) {
			return s.Conversations.CreateInProject(ctx, "one", "", false, project.ID, "")
		}},
		{"temporary", "account agent fixture", false, false, func() (*ent.Conversation, error) {
			return s.Conversations.CreateTemporaryConversation(ctx, "one", "", "ssh-fixture")
		}},
		{"plan", "account agent fixture", false, true, func() (*ent.Conversation, error) { return s.Conversations.Create(ctx, "one", "", false) }},
	}
	for _, test := range loop {
		t.Run(test.name, func(t *testing.T) {
			chat, err := test.create()
			if err != nil {
				t.Fatal(err)
			}
			j := turnstate.Job{
				Identity:  turnstate.Identity{Account: "one", Conversation: chat.ID, Kind: string(chat.Kind)},
				Temporary: chat.Temporary,
				Plan:      test.plan,
			}
			j.Project, err = turnstate.ReadProject(ctx, s.DB.Client, j.Account, chat.GroupID)
			if err != nil {
				t.Fatal(err)
			}
			tools, cwd := s.Tools.Assemble(j)
			items := make(map[string]tool.Tool, len(tools))
			for _, item := range tools {
				items[item.Info().Name] = item
			}
			invoke := func(name string, input map[string]any) (tool.Result, error) {
				t.Helper()
				item := items[name]
				if item == nil {
					t.Fatalf("missing tool %s", name)
				}
				body, err := json.Marshal(input)
				if err != nil {
					t.Fatal(err)
				}
				return item.Run(ctx, model.ToolCall{Name: name, Input: string(body)})
			}
			check := func(name string, input map[string]any, want string) string {
				t.Helper()
				result, err := invoke(name, input)
				if err != nil || result.IsError || !strings.Contains(result.Content, want) {
					t.Fatalf("%s result %+v, want %q, err=%v", name, result, want, err)
				}
				return result.Content
			}
			name := filepath.Join(remoteRoot, "workspace.txt")
			check("read", map[string]any{"path": remote("fixture", name)}, "remote agent fixture")
			foreign, err := invoke("read", map[string]any{"path": remote("foreign", name)})
			if err == nil && !foreign.IsError {
				t.Fatalf("foreign device exposed to the Agent: %+v", foreign)
			}
			if test.plan {
				check("read", map[string]any{"path": remote("unverified", name)}, "remote agent fixture")
				check("shell", map[string]any{"cwd": remote("unverified", remoteRoot), "command": "find . -name '*.txt'"}, "workspace.txt")
				connections, _, err := s.Devices.ListWithKeys(ctx, "one")
				if err != nil {
					t.Fatal(err)
				}
				for _, item := range connections {
					if item.Alias == "unverified" && item.Fingerprint != fingerprint {
						t.Fatal("planning did not capture the device fingerprint")
					}
				}
			}
			location := remote("fixture", remoteRoot)
			initial := cwd()
			check("clara__source__list", map[string]any{"type": "ssh", "capability": "shell"}, "sftp://fixture/")
			for _, obsolete := range []string{"pwd", "grep", "glob", "copy"} {
				if items[obsolete] != nil {
					t.Fatalf("registered obsolete tool %s", obsolete)
				}
			}
			check("read", map[string]any{"path": "workspace.txt"}, test.localText)
			if test.name == "ordinary" {
				file := filepath.Join(remoteRoot, "edit-fixture.txt")
				if err := os.WriteFile(file, []byte("first\n"), 0600); err != nil {
					t.Fatal(err)
				}
				check("read", map[string]any{"path": location + "/edit-fixture.txt"}, "first")
				check("edit", map[string]any{"path": location + "/edit-fixture.txt", "edits": []map[string]string{{"oldText": "first", "newText": "first\nadded"}}}, "Successfully replaced")
				check("edit", map[string]any{"path": location + "/edit-fixture.txt", "edits": []map[string]string{{"oldText": "first", "newText": "updated"}}}, "Successfully replaced")
				if body, err := os.ReadFile(file); err != nil || string(body) != "updated\nadded\n" {
					t.Fatalf("unexpected remote file body: %q, %v", body, err)
				}
			}
			check("shell", map[string]any{"command": "echo fixture", "cwd": location}, "fixture SSH exec")
			local := agentfs.ProjectPath(turnstate.WorkspaceRoot(j.Project))
			locationURI := "local://" + local
			if cwd() != initial {
				t.Fatalf("shell changed workspace from %q to %q", initial, cwd())
			}
			if result, err := invoke("shell", map[string]any{"command": "cat workspace.txt"}); err == nil && !result.IsError {
				t.Fatalf("local shell unexpectedly ran: %+v", result)
			}

			if !test.resident && !test.plan {
				destination := locationURI + "/copied-" + test.name + ".txt"
				check("clara__transfer__copy", map[string]any{"from": remote("fixture", name), "to": destination}, "Copied ")
				check("read", map[string]any{"path": destination}, "remote agent fixture")
			}
			text := check("read", map[string]any{"path": local + "/workspace.txt"}, test.localText)
			if !strings.HasPrefix(text, test.localText) {
				t.Fatalf("local read included non-file content: %s", text)
			}
			s.Devices.SetSSHEnabled(false)
			t.Cleanup(func() { s.Devices.SetSSHEnabled(true) })
			for _, blocked := range []struct {
				name  string
				input map[string]any
			}{
				{"read", map[string]any{"path": location + "/workspace.txt"}},
				{"shell", map[string]any{"command": "cat workspace.txt", "cwd": location}},
			} {
				result, err := invoke(blocked.name, blocked.input)
				if err == nil && !result.IsError {
					t.Fatalf("%s switched or used the disabled workspace: %+v", blocked.name, result)
				}
				if !errors.Is(err, agentfs.ErrWorkspaceUnavailable) && !strings.Contains(result.Content, agentfs.ErrWorkspaceUnavailable.Error()) {
					t.Errorf("%s did not report the workspace as unavailable: %+v, %v", blocked.name, result, err)
				}
			}
			if cwd() != initial {
				t.Fatalf("disabled workspace silently switched to %q", cwd())
			}
			check("clara__source__list", map[string]any{"type": "ssh"}, "[]")
			check("read", map[string]any{"path": "workspace.txt"}, test.localText)
			if result, err := invoke("shell", map[string]any{"command": "cat workspace.txt"}); err == nil && !result.IsError {
				t.Fatalf("local shell unexpectedly ran: %+v", result)
			}
		})
	}
	t.Run("delegated-exploration-in-plan", func(t *testing.T) {
		chat := agenttest.OrdinaryTest(t, s)
		if err := s.Conversations.SetPlanMode(ctx, "one", chat.ID, true); err != nil {
			t.Fatal(err)
		}
		location := remote("fixture", remoteRoot)
		capture := &agenttest.CapturedPromptModel{}
		capture.Reply = func(ctx context.Context, call model.Call, step int) (model.StreamResponse, error) {
			if !plantool.InMode(ctx) {
				t.Errorf("model call %d lost the parent plan mode", step)
			}
			switch step {
			case 1:
				return agenttest.KnowledgeFixtureCall(t, "clara__source__list", map[string]any{"type": "ssh"}), nil
			case 2:
				agenttest.RequirePromptText(t, agenttest.MemoryToolResult(t, call, "clara__source__list"), "sftp://fixture/")
				return agenttest.KnowledgeFixtureCall(t, "clara__subagent__spawn", map[string]any{
					"name": "inspect", "role": "researcher", "task": "Inspect this workspace.", "wait": true, "location": map[string]string{"folder": location},
				}), nil
			case 3:
				return nil, &model.ProviderError{StatusCode: 502, ResponseHeaders: map[string]string{"retry-after-ms": "1"}}
			case 4:
				agenttest.RequirePromptText(t, agenttest.PromptLayerText(call, model.MessageRoleDeveloper), "Current mode: plan")
				agenttest.RequirePromptText(t, agenttest.PromptLayerText(call, model.MessageRoleUser), "<cwd>"+location+"</cwd>")
				return agenttest.KnowledgeFixtureCall(t, "read", map[string]any{"path": "workspace.txt"}), nil
			case 5:
				return agenttest.KnowledgeFixtureCall(t, "shell", map[string]any{"command": "echo fixture"}), nil
			case 6:
				return agenttest.KnowledgeFixtureCall(t, "read", map[string]any{"path": "local:///mnt/workspace.txt"}), nil
			case 7:
				return agenttest.ResidentTextStream("Research finished."), nil
			case 8:
				return agenttest.KnowledgeFixtureCall(t, "shell", map[string]any{"command": "echo fixture", "cwd": location}), nil
			case 9:
				return agenttest.KnowledgeFixtureCall(t, "write", map[string]any{"path": location + "/blocked.txt", "content": "blocked"}), nil
			case 10:
				denied, ok := model.AsToolResultOutputType[model.ToolResultOutputContentError](agenttest.QuestionTestResults(call)["write-fixture"])
				if !ok || denied.Error == nil || !strings.Contains(denied.Error.Error(), "Plan Mode") {
					t.Errorf("planning write did not hit the tool authorizer: %+v", denied)
				}
				return agenttest.ResidentTextStream("Ready."), nil
			}
			return nil, errors.New("unexpected model call")
		}
		s.Model = capture
		agenttest.SubmitTest(t, s, chat.ID, "Delegate the inspection", "steer")
		if err := s.Execution.Run(ctx, agenttest.NextJob(t, s, chat.ID)); err != nil {
			t.Fatal(err)
		}
		if len(capture.Calls) != 10 {
			t.Fatalf("model received %d calls, want 10", len(capture.Calls))
		}
		agenttest.RequirePromptText(t, agenttest.MemoryToolResult(t, capture.Calls[4], "read"), "remote agent fixture")
		agenttest.RequirePromptText(t, agenttest.MemoryToolResult(t, capture.Calls[5], "shell"), "fixture SSH exec")
		agenttest.RequirePromptText(t, agenttest.PromptLayerText(capture.Calls[6], model.MessageRoleUser), "<cwd>"+location+"</cwd>")
		agenttest.RequirePromptText(t, agenttest.MemoryToolResult(t, capture.Calls[7], "clara__subagent__spawn"), "Research finished.")
		agenttest.RequirePromptText(t, agenttest.MemoryToolResult(t, capture.Calls[8], "shell"), "fixture SSH exec")
		saved, err := s.Conversations.Get(ctx, "one", chat.ID)
		if err != nil || saved.Cwd != chat.Cwd {
			t.Fatalf("delegation lost the parent's persistent working directory: %+v, %v", saved, err)
		}
		if _, err := os.Stat(filepath.Join(remoteRoot, "blocked.txt")); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("plan wrote a remote file: %v", err)
		}
	})
	t.Run("image-view-in-plan", func(t *testing.T) {
		ctx := t.Context()
		const filename = "\u622a\u56fe.png"
		name := filepath.Join(remoteRoot, filename)
		bitmap := image.NewNRGBA(image.Rect(0, 0, 6, 4))
		bitmap.Set(0, 0, image.Black)
		var encoded bytes.Buffer
		if err := png.Encode(&encoded, bitmap); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(name, encoded.Bytes(), 0600); err != nil {
			t.Fatal(err)
		}
		chat := agenttest.OrdinaryTest(t, s)
		if err := s.Conversations.SetPlanMode(ctx, "one", chat.ID, true); err != nil {
			t.Fatal(err)
		}
		cwd := remote("fixture", remoteRoot)
		if err := s.DB.Conversation.UpdateOneID(chat.ID).SetCwd(cwd).Exec(ctx); err != nil {
			t.Fatal(err)
		}
		capture := &agenttest.InputImageCapture{Modalities: []string{"text", "image"}}
		capture.Reply = func(_ context.Context, call model.Call, step int) (model.StreamResponse, error) {
			switch step {
			case 1:
				if !agenttest.PromptTool(call, redaction.ImageViewToolName) {
					t.Fatal("planning did not advertise view")
				}
				return agenttest.KnowledgeFixtureCall(t, redaction.ImageViewToolName, map[string]any{"path": remote("foreign", name)}), nil
			case 2:
				denied, ok := model.AsToolResultOutputType[model.ToolResultOutputContentError](agenttest.QuestionTestResults(call)[redaction.ImageViewToolName+"-fixture"])
				if len(agenttest.ImageParts(call.Prompt)) != 0 || !ok || denied.Error == nil || !strings.Contains(denied.Error.Error(), "cannot be opened") {
					t.Fatal("planning opened an image from a foreign device")
				}
				return agenttest.ResidentPartsStream(
					agenttest.FixtureToolCall("pinned-fixture", redaction.ImageViewToolName, `{"path":"`+filename+`"}`),
					model.StreamPart{Type: model.StreamPartTypeFinish, FinishReason: model.FinishReasonToolCalls},
				), nil
			case 3:
				pictures := agenttest.ImageParts(call.Prompt)
				if len(pictures) != 1 || pictures[0].Filename != filename || pictures[0].MediaType != "image/png" {
					t.Fatalf("pinned remote image = %+v", pictures)
				}
				config, err := png.DecodeConfig(bytes.NewReader(pictures[0].Data))
				if err != nil || image.Pt(config.Width, config.Height) != bitmap.Bounds().Size() {
					t.Fatalf("pinned remote image dimensions = %dx%d, %v", config.Width, config.Height, err)
				}
				return agenttest.ResidentTextStream("Inspected the remote screenshot."), nil
			default:
				t.Fatalf("unexpected model call %d", step)
				return nil, nil
			}
		}
		s.Model = capture
		sent := agenttest.SubmitTest(t, s, chat.ID, "Inspect the remote screenshot", "steer")
		if err := s.Execution.Run(ctx, agenttest.NextJob(t, s, chat.ID)); err != nil {
			t.Fatal(err)
		}
		if len(capture.Calls) != 3 {
			t.Fatalf("model received %d calls, want 3", len(capture.Calls))
		}
		agenttest.RequireNoPersistedInputImages(t, s, sent.TurnID)
	})
}
