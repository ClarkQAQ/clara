package agent

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"image"
	"image/png"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	ent "clara/ent/cloud"
	"clara/internal/agentfs"
	"clara/internal/device"
	"clara/internal/secret"
	"clara/pkg/model"
	"clara/pkg/tool"
	"github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"
)

func setupAgentSSHWorkspace(t testing.TB, onConnect func()) (*Service, string, string) {
	t.Helper()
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
	keys, err := s.Devices.Keys(ctx, "one")
	if err != nil || len(keys) != 1 {
		t.Fatalf("device fixture key: %d keys, %v", len(keys), err)
	}
	address, fingerprint := startAgentSSHFixture(t, keys[0].Fingerprint, onConnect)
	remoteRoot, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(remoteRoot, "workspace.txt"), []byte("remote agent fixture\n"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, config := range []device.Config{
		{AccountID: "one", Alias: "fixture", Fingerprint: fingerprint},
		{AccountID: "one", Alias: "unverified"},
		{AccountID: "two", Alias: "foreign", Fingerprint: fingerprint},
	} {
		config.Address, config.Username, config.Enabled = address, "fixture", true
		if err := s.Devices.Put(ctx, config); err != nil {
			t.Fatal(err)
		}
	}
	return s, remoteRoot, fingerprint
}

func TestTopLevelAgentSSHWorkspace(t *testing.T) {
	ctx := t.Context()
	s, remoteRoot, fingerprint := setupAgentSSHWorkspace(t, nil)
	project := testProject(t, s, "ssh-workspace")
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
		{"clara", "account agent fixture", true, false, func() (*ent.Conversation, error) { return s.Create(ctx, "one", "", true) }},
		{"ordinary", "account agent fixture", false, false, func() (*ent.Conversation, error) { return s.Create(ctx, "one", "", false) }},
		{"project", "project agent fixture", false, false, func() (*ent.Conversation, error) {
			return s.CreateInProject(ctx, "one", "", false, project.ID, "")
		}},
		{"temporary", "account agent fixture", false, false, func() (*ent.Conversation, error) {
			return s.CreateTemporaryConversation(ctx, "one", "", "ssh-fixture")
		}},
		{"plan", "account agent fixture", false, true, func() (*ent.Conversation, error) { return s.Create(ctx, "one", "", false) }},
	}
	for _, test := range loop {
		t.Run(test.name, func(t *testing.T) {
			chat, err := test.create()
			if err != nil {
				t.Fatal(err)
			}
			j := job{account: "one", conversation: chat.ID, kind: string(chat.Kind), temporary: chat.Temporary, plan: test.plan}
			j.project, err = readProject(ctx, s.DB.Client, j.account, chat.GroupID)
			if err != nil {
				t.Fatal(err)
			}
			tools, cwd := s.assembleTools(j)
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
				check("glob", map[string]any{"path": remote("unverified", remoteRoot), "pattern": "*.txt"}, "workspace.txt")
				check("grep", map[string]any{"path": remote("unverified", remoteRoot), "query": "remote agent"}, "remote agent fixture")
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
			check("pwd", map[string]any{"path": location}, location)
			if cwd() != location {
				t.Fatalf("active workspace: %q, want %q", cwd(), location)
			}
			check("read", map[string]any{"path": "workspace.txt"}, "remote agent fixture")
			if test.name == "ordinary" {
				file := filepath.Join(remoteRoot, "edit-fixture.txt")
				if err := os.WriteFile(file, []byte("first\n"), 0600); err != nil {
					t.Fatal(err)
				}
				check("read", map[string]any{"path": "edit-fixture.txt"}, "first")
				check("edit", map[string]any{"path": "edit-fixture.txt", "edits": []map[string]string{{"oldText": "first", "newText": "first\nadded"}}}, "Successfully replaced")
				check("edit", map[string]any{"path": "edit-fixture.txt", "edits": []map[string]string{{"oldText": "first", "newText": "updated"}}}, "Successfully replaced")
				if body, err := os.ReadFile(file); err != nil || string(body) != "updated\nadded\n" {
					t.Fatalf("unexpected remote file body: %q, %v", body, err)
				}
			}
			check("shell", map[string]any{"command": "echo fixture"}, "fixture SSH exec")
			local := agentfs.ProjectPath(workspaceRoot(j.project))
			locationURI := "local://" + local
			check("pwd", map[string]any{"path": locationURI}, local)
			if result, err := invoke("shell", map[string]any{"command": "cat workspace.txt"}); err == nil && !result.IsError {
				t.Fatalf("local shell unexpectedly ran: %+v", result)
			}
			check("pwd", map[string]any{"path": location}, location)
			if !test.resident && !test.plan {
				destination := locationURI + "/copied-" + test.name + ".txt"
				check("copy", map[string]any{"from": remote("fixture", name), "to": destination}, "Copied ")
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
				{"pwd", map[string]any{}},
				{"pwd", map[string]any{"path": location}},
				{"read", map[string]any{"path": "workspace.txt"}},
				{"shell", map[string]any{"command": "cat workspace.txt"}},
			} {
				result, err := invoke(blocked.name, blocked.input)
				if err == nil && !result.IsError {
					t.Fatalf("%s switched or used the disabled workspace: %+v", blocked.name, result)
				}
				if !errors.Is(err, agentfs.ErrWorkspaceUnavailable) && !strings.Contains(result.Content, agentfs.ErrWorkspaceUnavailable.Error()) {
					t.Errorf("%s did not report the workspace as unavailable: %+v, %v", blocked.name, result, err)
				}
			}
			if cwd() != location {
				t.Fatalf("disabled workspace silently switched to %q", cwd())
			}
			check("pwd", map[string]any{"path": locationURI}, locationURI)
			check("read", map[string]any{"path": "workspace.txt"}, test.localText)
			if result, err := invoke("shell", map[string]any{"command": "cat workspace.txt"}); err == nil && !result.IsError {
				t.Fatalf("local shell unexpectedly ran: %+v", result)
			}
		})
	}
	t.Run("delegated-exploration-in-plan", func(t *testing.T) {
		chat := ordinaryTest(t, s)
		if err := s.SetPlanMode(ctx, "one", chat.ID, true); err != nil {
			t.Fatal(err)
		}
		location := remote("fixture", remoteRoot)
		capture := &capturedPromptModel{}
		capture.reply = func(ctx context.Context, call model.Call, step int) (model.StreamResponse, error) {
			if !tool.InPlanMode(ctx) {
				t.Errorf("model call %d lost the parent plan mode", step)
			}
			switch step {
			case 1:
				return knowledgeFixtureCall(t, "pwd", map[string]any{"path": location}), nil
			case 2:
				requirePromptText(t, memoryToolResult(t, call, "pwd"), location)
				return knowledgeFixtureCall(t, "subagent_task", map[string]any{
					"task_name": "inspect", "role": "researcher", "message": "Inspect this workspace.",
				}), nil
			case 3:
				return nil, &model.ProviderError{StatusCode: 502, ResponseHeaders: map[string]string{"retry-after-ms": "1"}}
			case 4:
				requirePromptText(t, promptLayerText(call, model.MessageRoleDeveloper), "Current mode: plan")
				requirePromptText(t, promptLayerText(call, model.MessageRoleUser), "<cwd>"+location+"</cwd>")
				return knowledgeFixtureCall(t, "read", map[string]any{"path": "workspace.txt"}), nil
			case 5:
				return knowledgeFixtureCall(t, "shell", map[string]any{"command": "echo fixture"}), nil
			case 6:
				return knowledgeFixtureCall(t, "pwd", map[string]any{"path": "local:///mnt"}), nil
			case 7:
				return residentTextStream("Research finished."), nil
			case 8:
				return knowledgeFixtureCall(t, "shell", map[string]any{"command": "echo fixture"}), nil
			case 9:
				return knowledgeFixtureCall(t, "write", map[string]any{"path": "blocked.txt", "content": "blocked"}), nil
			case 10:
				denied, ok := model.AsToolResultOutputType[model.ToolResultOutputContentError](questionTestResults(call)["write-fixture"])
				if !ok || denied.Error == nil || !strings.Contains(denied.Error.Error(), "Plan Mode") {
					t.Errorf("planning write did not hit the tool authorizer: %+v", denied)
				}
				return residentTextStream("Ready."), nil
			}
			return nil, errors.New("unexpected model call")
		}
		s.Model = capture
		submitTest(t, s, chat.ID, "Delegate the inspection", "steer")
		if err := s.run(ctx, nextJob(t, s, chat.ID)); err != nil {
			t.Fatal(err)
		}
		if len(capture.calls) != 10 {
			t.Fatalf("model received %d calls, want 10", len(capture.calls))
		}
		requirePromptText(t, memoryToolResult(t, capture.calls[4], "read"), "remote agent fixture")
		requirePromptText(t, memoryToolResult(t, capture.calls[5], "shell"), "fixture SSH exec")
		requirePromptText(t, memoryToolResult(t, capture.calls[6], "pwd"), "local:///mnt")
		requirePromptText(t, memoryToolResult(t, capture.calls[7], "subagent_task"), "Research finished.")
		requirePromptText(t, memoryToolResult(t, capture.calls[8], "shell"), "fixture SSH exec")
		saved, err := s.Get(ctx, "one", chat.ID)
		if err != nil || saved.Cwd != location {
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
		chat := ordinaryTest(t, s)
		if err := s.SetPlanMode(ctx, "one", chat.ID, true); err != nil {
			t.Fatal(err)
		}
		cwd := remote("fixture", remoteRoot)
		if err := s.DB.Conversation.UpdateOneID(chat.ID).SetCwd(cwd).Exec(ctx); err != nil {
			t.Fatal(err)
		}
		capture := &inputImageCapture{modalities: []string{"text", "image"}}
		capture.reply = func(_ context.Context, call model.Call, step int) (model.StreamResponse, error) {
			switch step {
			case 1:
				if !promptTool(call, imageViewToolName) {
					t.Fatal("planning did not advertise view")
				}
				return knowledgeFixtureCall(t, imageViewToolName, map[string]any{"path": remote("foreign", name)}), nil
			case 2:
				denied, ok := model.AsToolResultOutputType[model.ToolResultOutputContentError](questionTestResults(call)[imageViewToolName+"-fixture"])
				if len(imageParts(call.Prompt)) != 0 || !ok || denied.Error == nil || !strings.Contains(denied.Error.Error(), "cannot be opened") {
					t.Fatal("planning opened an image from a foreign device")
				}
				return residentPartsStream(
					fixtureToolCall("pinned-fixture", imageViewToolName, `{"path":"`+filename+`"}`),
					model.StreamPart{Type: model.StreamPartTypeFinish, FinishReason: model.FinishReasonToolCalls},
				), nil
			case 3:
				pictures := imageParts(call.Prompt)
				if len(pictures) != 1 || pictures[0].Filename != filename || pictures[0].MediaType != "image/png" {
					t.Fatalf("pinned remote image = %+v", pictures)
				}
				config, err := png.DecodeConfig(bytes.NewReader(pictures[0].Data))
				if err != nil || image.Pt(config.Width, config.Height) != bitmap.Bounds().Size() {
					t.Fatalf("pinned remote image dimensions = %dx%d, %v", config.Width, config.Height, err)
				}
				return residentTextStream("Inspected the remote screenshot."), nil
			default:
				t.Fatalf("unexpected model call %d", step)
				return nil, nil
			}
		}
		s.Model = capture
		sent := submitTest(t, s, chat.ID, "Inspect the remote screenshot", "steer")
		if err := s.run(ctx, nextJob(t, s, chat.ID)); err != nil {
			t.Fatal(err)
		}
		if len(capture.calls) != 3 {
			t.Fatalf("model received %d calls, want 3", len(capture.calls))
		}
		requireNoPersistedInputImages(t, s, sent.TurnID)
	})
}

func startAgentSSHFixture(t testing.TB, clientFingerprint string, onConnect func()) (address, fingerprint string) {
	t.Helper()
	_, private, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := ssh.NewSignerFromKey(private)
	if err != nil {
		t.Fatal(err)
	}
	config := &ssh.ServerConfig{PublicKeyCallback: func(conn ssh.ConnMetadata, key ssh.PublicKey) (*ssh.Permissions, error) {
		if conn.User() != "fixture" || ssh.FingerprintSHA256(key) != clientFingerprint {
			return nil, errors.New("unexpected test SSH user or key")
		}
		return nil, nil
	}}
	config.AddHostKey(signer)
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			if onConnect != nil {
				onConnect()
			}
			go serveAgentSSHFixture(conn, config)
		}
	}()
	return listener.Addr().String(), ssh.FingerprintSHA256(signer.PublicKey())
}

func serveAgentSSHFixture(conn net.Conn, config *ssh.ServerConfig) {
	defer conn.Close()
	_, channels, requests, err := ssh.NewServerConn(conn, config)
	if err != nil {
		return
	}
	go ssh.DiscardRequests(requests)
	for incoming := range channels {
		if incoming.ChannelType() != "session" {
			_ = incoming.Reject(ssh.UnknownChannelType, "session required")
			continue
		}
		channel, requests, err := incoming.Accept()
		if err != nil {
			return
		}
		go func() {
			defer channel.Close()
			for req := range requests {
				switch req.Type {
				case "subsystem":
					_ = req.Reply(true, nil)
					server, err := sftp.NewServer(channel)
					if err == nil {
						defer server.Close()
						_ = server.Serve()
					}
					return
				case "exec":
					_ = req.Reply(true, nil)
					if bytes.Contains(req.Payload, []byte("fixture-large.txt")) {
						_, _ = channel.Write(bytes.Repeat([]byte("x"), 1<<20))
					} else {
						_, _ = channel.Write([]byte("fixture SSH exec\n"))
					}
					_, _ = channel.SendRequest("exit-status", false, binary.BigEndian.AppendUint32(nil, 0))
					return
				default:
					_ = req.Reply(false, nil)
				}
			}
		}()
	}
}
