package agent

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"clara/internal/device"
	"clara/internal/deviceagent"
	"clara/pkg/model"
	"clara/pkg/tool"
	"github.com/coder/websocket"
)

func TestTopLevelAgentDesktopWorkspace(t *testing.T) {
	ctx := t.Context()
	s := testService(t)
	s.Devices = &device.Service{DB: s.DB}
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	const id = "ABCD-1234_abcd"
	const other = "EFGH-5678_efgh"
	connectAgentDesktop(t, s, id)
	connectAgentDesktop(t, s, other)

	homePath := filepath.ToSlash(home)
	if runtime.GOOS == "windows" {
		homePath = "/" + homePath
	}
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
					return knowledgeFixtureCall(t, "read", map[string]any{"path": "sample.txt", "anchored": true}), nil
				case 3:
					header, _, _ := strings.Cut(memoryToolResult(t, call, "read"), "\n")
					return knowledgeFixtureCall(t, "edit", map[string]any{"input": header + "\nPUT 1.=1:\n+" + role}), nil
				case 4:
					return knowledgeFixtureCall(t, "exec_command", map[string]any{"cmd": command}), nil
				case 5:
					return knowledgeFixtureCall(t, "copy", map[string]any{"from": location + "/sample.txt", "to": "local:///mnt/space" + destination}), nil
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
			requirePromptText(t, requireDeveloperPrefix(t, capture.calls[0]), "Device fixture", runtime.GOOS, tool.LocalShellName(), homeURL, otherURL)
			requirePromptText(t, promptLayerText(capture.calls[0], model.MessageRoleUser), "<root>device://"+id+"/</root>", "<root>device://"+other+"/</root>")
			requirePromptText(t, memoryToolResult(t, capture.calls[1], "pwd"), location)
			requirePromptText(t, memoryToolResult(t, capture.calls[2], "read"), "1:sample")
			requirePromptText(t, memoryToolResult(t, capture.calls[3], "edit"), "1:"+role)
			requirePromptText(t, memoryToolResult(t, capture.calls[4], "exec_command"), "Exit 0", role)
			requirePromptText(t, memoryToolResult(t, capture.calls[5], "copy"), "Copied ")
			if saved, err := s.Get(ctx, "one", chat.ID); err != nil || saved.Cwd != location {
				t.Fatalf("device cwd not persisted: %+v, %v", saved, err)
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

func connectAgentDesktop(t *testing.T, s *Service, id string) {
	t.Helper()
	ctx := t.Context()
	login, err := s.DB.Session.Create().SetID("session-" + id).SetAccountID("one").SetDesktop(true).
		SetClientID(id).SetDeviceName("Device fixture").SetPlatform(runtime.GOOS).Save(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var handlers sync.WaitGroup
	site := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		handlers.Add(1)
		defer handlers.Done()
		conn, err := websocket.Accept(w, r, nil)
		if err != nil {
			t.Error(err)
			return
		}
		defer conn.CloseNow()
		s.Devices.ServeDesktop(r.Context(), login, conn, func(context.Context) error { return nil })
	}))
	t.Cleanup(func() {
		site.Close()
		handlers.Wait()
	})
	config := t.TempDir()
	state, err := json.Marshal(map[string]string{"device_id": id, "account_id": "one", "instance": site.URL, "token": "fixture"})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(config, "state.json"), state, 0600); err != nil {
		t.Fatal(err)
	}
	connector, err := deviceagent.Open(config)
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- connector.Run(ctx, nil, nil, func(deviceagent.Status) {}) }()
	t.Cleanup(func() {
		if err := <-done; err != nil {
			t.Error(err)
		}
		if err := connector.Close(); err != nil {
			t.Error(err)
		}
	})
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); {
		devices, err := s.Devices.Desktops(ctx, "one")
		if err != nil {
			t.Fatal(err)
		}
		for _, desktop := range devices {
			if desktop.ID == id && desktop.Online {
				return
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("device did not connect")
}
