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

	"clara/internal/db/ent"
	"clara/internal/device"
	"clara/internal/secret"
	"clara/pkg/model"
	"clara/pkg/tool"
	"github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"
)

func TestTopLevelAgentSSHWorkspace(t *testing.T) {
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
	keys, err := s.Devices.Keys(ctx, "one")
	if err != nil || len(keys) != 1 {
		t.Fatalf("device fixture key: %d keys, %v", len(keys), err)
	}
	address, fingerprint := startAgentSSHFixture(t, keys[0].Fingerprint)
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
				for _, tool := range []string{"exec_command", "write", "copy", "edit", "pwd"} {
					if items[tool] != nil {
						t.Fatalf("planning advertised %s", tool)
					}
				}
				unknown, err := invoke("read", map[string]any{"path": remote("unverified", name)})
				if err == nil && !unknown.IsError {
					t.Fatalf("planning read from an unverified device: %+v", unknown)
				}
				connections, _, err := s.Devices.ListWithKeys(ctx, "one")
				if err != nil {
					t.Fatal(err)
				}
				for _, item := range connections {
					if item.Alias == "unverified" && item.Fingerprint != "" {
						t.Fatal("planning recorded a host fingerprint")
					}
				}
			} else {
				location := remote("fixture", remoteRoot)
				check("pwd", map[string]any{"path": location}, location)
				if cwd() != location {
					t.Fatalf("active workspace: %q, want %q", cwd(), location)
				}
				check("read", map[string]any{"path": "workspace.txt"}, "remote agent fixture")
				if test.name == "ordinary" {
					file := filepath.Join(remoteRoot, "anchor-fixture.txt")
					if err := os.WriteFile(file, []byte("first\n"), 0600); err != nil {
						t.Fatal(err)
					}
					initial := check("read", map[string]any{"path": "anchor-fixture.txt", "anchored": true}, "\n1:first")
					header, _, _ := strings.Cut(initial, "\n")
					added := check("edit", map[string]any{"input": header + "\nPUT >1:\n+added"}, "\n2:added")
					header, _, _ = strings.Cut(added, "\n")
					check("edit", map[string]any{"input": header + "\nPUT 1.=1:\n+updated"}, "\n1:updated")
					if body, err := os.ReadFile(file); err != nil || string(body) != "updated\nadded\n" {
						t.Fatalf("unexpected remote file body: %q, %v", body, err)
					}
				}
				check("exec_command", map[string]any{"cmd": "echo fixture"}, "fixture SSH exec")
				check("exec_command", map[string]any{"workdir": "local:///mnt/space", "cmd": "cat workspace.txt"}, test.localText)
				if !test.resident {
					destination := "local:///mnt/space/copied-" + test.name + ".txt"
					check("copy", map[string]any{"from": remote("fixture", name), "to": destination}, "Copied ")
					check("read", map[string]any{"path": destination}, "remote agent fixture")
				}
			}
			text := check("read", map[string]any{"path": "/mnt/space/workspace.txt", "anchored": true}, test.localText)
			if !test.resident && !strings.HasPrefix(text, "[/mnt/space/workspace.txt#") {
				t.Fatalf("ordinary local read changed anchor format: %s", text)
			}
		})
	}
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
					t.Fatal("planning did not advertise image_view")
				}
				return knowledgeFixtureCall(t, imageViewToolName, map[string]any{"path": remote("unverified", name)}), nil
			case 2:
				denied, ok := model.AsToolResultOutputType[model.ToolResultOutputContentError](questionTestResults(call)[imageViewToolName+"-fixture"])
				if len(imageParts(call.Prompt)) != 0 || !ok || denied.Error == nil || !strings.Contains(denied.Error.Error(), "cannot be opened") {
					t.Fatal("planning opened an image from an unverified device")
				}
				return residentPartsStream(
					model.StreamPart{Type: model.StreamPartTypeToolCall, ID: "pinned-fixture", ToolCallName: imageViewToolName, ToolCallInput: `{"path":"` + filename + `"}`},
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

func startAgentSSHFixture(t *testing.T, clientFingerprint string) (address, fingerprint string) {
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
					_, _ = channel.Write([]byte("fixture SSH exec\n"))
					_, _ = channel.SendRequest("exit-status", false, binary.BigEndian.AppendUint32(nil, 0))
					return
				default:
					_ = req.Reply(false, nil)
				}
			}
		}()
	}
}
