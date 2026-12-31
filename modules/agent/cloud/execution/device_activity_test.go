package execution_test

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"clara/internal/selected/agent/cloud/agenttest"
	chats "clara/internal/selected/chat/cloud"
	"clara/internal/selected/storage/cloud/agentfs"
	"clara/pkg/appwire"
	"clara/pkg/core"
	"clara/pkg/model"
	"github.com/coder/websocket/wsjson"
)

func TestDeviceActivityDuringExecution(t *testing.T) {
	s, remote, _ := agenttest.SetupAgentSSHWorkspace(t, nil)
	const desktop = agenttest.DesktopFixtureID
	home, path := agenttest.DesktopDirectory(t, s, desktop)
	if err := os.WriteFile(filepath.Join(home, "note.txt"), []byte("sample"), 0600); err != nil {
		t.Fatal(err)
	}
	localURI := agentfs.Target{Scheme: "device", Alias: desktop, Path: path.String()}.String()
	remoteURI := agentfs.Target{Scheme: "sftp", Alias: "fixture", Path: remote}.String()
	chat := agenttest.OrdinaryTest(t, s)
	check := func(kind, id string, active bool, dirs ...string) {
		t.Helper()
		got := s.Devices.ActiveConversations("one", kind, id)
		if !active && len(got) == 0 {
			return
		}
		if !active || len(got) != 1 || got[0].ID != chat.ID || !slices.Equal(got[0].Directories, dirs) {
			t.Errorf("%s/%s: got %+v, want active=%v directories=%q", kind, id, got, active, dirs)
		}
	}
	language := &agenttest.CapturedPromptModel{Reply: func(_ context.Context, _ model.Call, step int) (model.StreamResponse, error) {
		switch step {
		case 1:
			return agenttest.KnowledgeFixtureCall(t, "clara__source__list", map[string]any{}), nil
		case 2:
			check("desktop", desktop, false)
			check("ssh", "fixture", false)
			return agenttest.KnowledgeFixtureCall(t, "read", map[string]any{"path": localURI + "/note.txt"}), nil
		case 3:
			check("desktop", desktop, true)
			return agenttest.KnowledgeFixtureCall(t, "shell", map[string]any{"command": "echo ok", "cwd": localURI}), nil
		case 4:
			check("desktop", desktop, true, path.String())
			return agenttest.KnowledgeFixtureCall(t, "clara__subagent__spawn", map[string]any{
				"name": "inspect", "role": "explorer", "task": "Read the file.", "wait": true, "location": map[string]string{"folder": remoteURI},
			}), nil
		case 5:
			check("ssh", "fixture", false)
			return agenttest.KnowledgeFixtureCall(t, "read", map[string]any{"path": "workspace.txt"}), nil
		case 6:
			check("ssh", "fixture", true, remote)
			return agenttest.ResidentTextStream("Read."), nil
		case 7:
			check("ssh", "fixture", true, remote)
			return agenttest.KnowledgeFixtureCall(t, "shell", map[string]any{"command": "echo ok", "cwd": "ssh://fixture/"}), nil
		default:
			check("ssh", "fixture", true, "/", remote)
			check("desktop", desktop, true, path.String())
			return agenttest.ResidentTextStream("Done."), nil
		}
	}}
	s.Model = language
	agenttest.SubmitTest(t, s, chat.ID, "Inspect device://"+desktop+" and sftp://fixture/", "steer")
	if err := s.Execution.Run(t.Context(), agenttest.NextJob(t, s, chat.ID)); err != nil {
		t.Fatal(err)
	}
	if len(language.Calls) != 8 {
		t.Fatalf("got %d model calls", len(language.Calls))
	}
	agenttest.RequirePromptText(t, agenttest.MemoryToolResult(t, language.Calls[5], "read"), "remote agent fixture")
	check("desktop", desktop, false)
	check("ssh", "fixture", false)
}

func TestDeviceActivityStopsWhenWaiting(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	s := agenttest.New(t)
	login := agenttest.OfflineDesktop(t, s)
	conn := agenttest.DesktopSocket(t, s, login)
	chat := agenttest.OrdinaryTest(t, s)
	if _, err := s.Conversations.SetPresentation(ctx, "one", chat.ID, chats.Presentation{RuntimeMode: new(core.Persistent)}); err != nil {
		t.Fatal(err)
	}
	cwd := "device://" + login.ClientID + "/startup"
	state := `{"Windows":{"term":{"terminal":"term","window":1,"cwd":"` + cwd + `","running":true,"status":"running","cols":80,"rows":24}}}`
	s.DB.TerminalSession.Create().SetID(chat.ID).SetConversationID(chat.ID).SetState([]byte(state)).ExecX(ctx)
	go func() {
		data := []byte(`{"Running":true}`)
		for range 2 {
			var req appwire.DesktopRequest
			if wsjson.Read(ctx, conn, &req) != nil || req.Method != "terminal.read" {
				return
			}
			if wsjson.Write(ctx, conn, appwire.DesktopResponse{ID: req.ID, More: true, Data: data}) != nil {
				return
			}
			if wsjson.Write(ctx, conn, appwire.DesktopResponse{ID: req.ID, Offset: int64(len(data))}) != nil {
				return
			}
		}
	}()
	s.Model = &agenttest.CapturedPromptModel{Reply: func(_ context.Context, _ model.Call, step int) (model.StreamResponse, error) {
		active := s.Devices.ActiveConversations("one", "desktop", login.ClientID)
		switch step {
		case 1:
			return agenttest.WebFixtureCall("clara__terminal__list", `{}`), nil
		case 2:
			if len(active) != 0 {
				t.Errorf("passive listing registered a conversation: %+v", active)
			}
			return agenttest.WebFixtureCall("clara__terminal__read", `{"window":1}`), nil
		case 3:
			if len(active) != 1 || active[0].ID != chat.ID || len(active[0].Directories) != 0 {
				t.Errorf("terminal read should not report the startup path as current: %+v", active)
			}
			conn.CloseNow()
			for s.Devices.DesktopReady("one", login.ClientID, login.ID) {
				if ctx.Err() != nil {
					return nil, ctx.Err()
				}
				time.Sleep(time.Millisecond)
			}
			return agenttest.KnowledgeFixtureCall(t, "shell", map[string]any{"command": "echo ok", "cwd": cwd}), nil
		default:
			return agenttest.ResidentTextStream("Done."), nil
		}
	}}
	agenttest.SubmitTest(t, s, chat.ID, "Inspect the terminal", "steer")
	j := agenttest.NextJob(t, s, chat.ID)
	if err := s.Execution.Run(ctx, j); err != nil {
		t.Fatal(err)
	}
	if s.DB.Run.GetX(ctx, j.Turn).WaitingDeviceID != login.ClientID {
		t.Fatal("run did not suspend")
	}
	if active := s.Devices.ActiveConversations("one", "desktop", login.ClientID); len(active) != 0 {
		t.Fatalf("waiting conversation still active: %+v", active)
	}
}
