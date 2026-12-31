package workspace_test

import (
	"context"
	"encoding/json"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"clara/internal/selected/agent/cloud/agenttest"
	"clara/internal/selected/devices/cloud"
	"clara/internal/testutil/desktopfixture"
	"clara/pkg/model"
	"clara/pkg/tool/shell"
)

func TestTopLevelAgentDesktopWorkspace(t *testing.T) {
	ctx := t.Context()
	s := agenttest.New(t)
	s.Devices = &device.Service{DB: s.DB}
	home, homePath := desktopfixture.Home(t)
	const id = "ABCD-1234_abcd"
	const other = "EFGH-5678_efgh"
	desktopfixture.Connect(t, s.Devices, "one", id)
	desktopfixture.Connect(t, s.Devices, "one", other)

	homeURL := (&url.URL{Scheme: "device", Host: id, Path: homePath}).String()
	otherURL := (&url.URL{Scheme: "device", Host: other, Path: homePath}).String()
	location := homeURL + "/work%20space"
	dir := filepath.Join(home, "work space")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	for _, role := range []string{"ordinary", "personal"} {
		t.Run(role, func(t *testing.T) {
			personal := role == "personal"
			chat, err := s.Conversations.Create(ctx, "one", "Device test", personal)
			if err != nil {
				t.Fatal(err)
			}
			file := filepath.Join(dir, "sample.txt")
			if err := os.WriteFile(file, []byte("sample\n"), 0600); err != nil {
				t.Fatal(err)
			}
			command := "cat sample.txt"
			if runtime.GOOS == "windows" {
				command = "type sample.txt"
			}
			destination := "/" + role + ".txt"
			capture := &agenttest.CapturedPromptModel{}
			capture.Reply = func(ctx context.Context, call model.Call, step int) (model.StreamResponse, error) {
				switch step {
				case 1:
					return agenttest.KnowledgeFixtureCall(t, "clara__source__list", map[string]any{"type": "device"}), nil
				case 2:
					return agenttest.KnowledgeFixtureCall(t, "read", map[string]any{"path": location + "/sample.txt"}), nil
				case 3:
					agenttest.RequirePromptText(t, agenttest.MemoryToolResult(t, call, "read"), "sample")
					return agenttest.KnowledgeFixtureCall(t, "edit", map[string]any{"path": location + "/sample.txt", "edits": []map[string]string{{"oldText": "sample", "newText": role}}}), nil
				case 4:
					return agenttest.KnowledgeFixtureCall(t, "shell", map[string]any{"command": command, "cwd": location}), nil
				case 5:
					return agenttest.KnowledgeFixtureCall(t, "clara__transfer__copy", map[string]any{"from": location + "/sample.txt", "to": "local:///mnt" + destination}), nil
				default:
					return capture.Fixture.Stream(ctx, call)
				}
			}
			s.Model = capture
			agenttest.SubmitTest(t, s, chat.ID, "Edit the device file and copy it here", "steer")
			j := agenttest.NextJob(t, s, chat.ID)
			if personal {
				err = s.Execution.Execute(ctx, j, s.Execution.StreamResident, s.Execution.CheckReply)
			} else {
				err = s.Execution.Run(ctx, j)
			}
			if err != nil || len(capture.Calls) < 6 {
				t.Fatalf("received %d model calls: %v", len(capture.Calls), err)
			}
			requireNoSSHWorkspace(t, capture.Calls[0])
			agenttest.RequirePromptText(t, agenttest.PromptLayerText(capture.Calls[0], model.MessageRoleUser), "Device fixture", runtime.GOOS, shell.LocalShellName(), homeURL, otherURL,
				"<root>device://"+id+"/</root>", "<root>device://"+other+"/</root>")
			agenttest.RequirePromptText(t, agenttest.MemoryToolResult(t, capture.Calls[1], "clara__source__list"), "device://"+id+"/")
			agenttest.RequirePromptText(t, agenttest.MemoryToolResult(t, capture.Calls[2], "read"), "sample")
			agenttest.RequirePromptText(t, agenttest.MemoryToolResult(t, capture.Calls[3], "edit"), "Successfully replaced", "sample.txt")
			agenttest.RequirePromptText(t, agenttest.MemoryToolResult(t, capture.Calls[4], "shell"), "Exit 0", role)
			agenttest.RequirePromptText(t, agenttest.MemoryToolResult(t, capture.Calls[5], "clara__transfer__copy"), "Copied ")
			if saved, err := s.Conversations.Get(ctx, "one", chat.ID); err != nil || saved.Cwd != chat.Cwd {
				t.Fatalf("command changed conversation cwd: %+v, %v", saved, err)
			}
			listing, err := s.Terminals.Action(ctx, "one", chat.ID, "viewer", []byte(`{"op":"list"}`))
			var state struct{ Cwd string }
			if err != nil || json.Unmarshal(listing, &state) != nil || state.Cwd != chat.Cwd {
				t.Fatalf("terminal viewer directory: %s %v", listing, err)
			}
			if body, err := os.ReadFile(file); err != nil || string(body) != role+"\n" {
				t.Fatalf("device file = %q, %v", body, err)
			}
			if body, err := s.Blobs.Read(ctx, "one", destination); err != nil || string(body) != role+"\n" {
				t.Fatalf("cloud copy = %q, %v", body, err)
			}
		})
	}
}
