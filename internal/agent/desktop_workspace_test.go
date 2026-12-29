package agent

import (
	"context"
	"encoding/json"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"clara/internal/device"
	"clara/internal/testutil/desktopfixture"
	"clara/pkg/model"
	"clara/pkg/tool"
)

func TestTopLevelAgentDesktopWorkspace(t *testing.T) {
	ctx := t.Context()
	s := testService(t)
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
			chat, err := s.Create(ctx, "one", "Device test", personal)
			if err != nil {
				t.Fatal(err)
			}
			if err := s.DB.Conversation.UpdateOneID(chat.ID).SetCwd("sftp://old-host/work").Exec(ctx); err != nil {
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
			capture := &capturedPromptModel{}
			capture.reply = func(ctx context.Context, call model.Call, step int) (model.StreamResponse, error) {
				switch step {
				case 1:
					return knowledgeFixtureCall(t, "pwd", map[string]any{"path": location}), nil
				case 2:
					return knowledgeFixtureCall(t, "read", map[string]any{"path": "sample.txt"}), nil
				case 3:
					requirePromptText(t, memoryToolResult(t, call, "read"), "sample")
					return knowledgeFixtureCall(t, "edit", map[string]any{"path": "sample.txt", "edits": []map[string]string{{"oldText": "sample", "newText": role}}}), nil
				case 4:
					return knowledgeFixtureCall(t, "shell", map[string]any{"command": command}), nil
				case 5:
					return knowledgeFixtureCall(t, "copy", map[string]any{"from": location + "/sample.txt", "to": "local:///mnt" + destination}), nil
				default:
					return capture.Demo.Stream(ctx, call)
				}
			}
			s.Model = capture
			submitTest(t, s, chat.ID, "Edit the device file and copy it here", "steer")
			j := nextJob(t, s, chat.ID)
			if personal {
				err = s.execute(ctx, j, s.Clara.stream, s.Clara.checkReply)
			} else {
				err = s.run(ctx, j)
			}
			if err != nil || len(capture.calls) < 6 {
				t.Fatalf("received %d model calls: %v", len(capture.calls), err)
			}
			requireNoSSHWorkspace(t, capture.calls[0])
			requirePromptText(t, promptLayerText(capture.calls[0], model.MessageRoleUser), "Device fixture", runtime.GOOS, tool.LocalShellName(), homeURL, otherURL,
				"<root>device://"+id+"/</root>", "<root>device://"+other+"/</root>")
			requirePromptText(t, memoryToolResult(t, capture.calls[1], "pwd"), location)
			requirePromptText(t, memoryToolResult(t, capture.calls[2], "read"), "sample")
			requirePromptText(t, memoryToolResult(t, capture.calls[3], "edit"), "Successfully replaced", "sample.txt")
			requirePromptText(t, memoryToolResult(t, capture.calls[4], "shell"), "Exit 0", role)
			requirePromptText(t, memoryToolResult(t, capture.calls[5], "copy"), "Copied ")
			if saved, err := s.Get(ctx, "one", chat.ID); err != nil || saved.Cwd != location {
				t.Fatalf("device cwd not persisted: %+v, %v", saved, err)
			}
			listing, err := s.TerminalAction(ctx, "one", chat.ID, "viewer", []byte(`{"op":"list"}`))
			var state struct{ Cwd string }
			if err != nil || json.Unmarshal(listing, &state) != nil || state.Cwd != location {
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
