package agent

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"clara/pkg/appwire"
	"clara/pkg/tool"
	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
)

func TestHostedTerminalLifecycle(t *testing.T) {
	for _, mode := range []string{"archive", "delete", "temporary"} {
		t.Run(mode, func(t *testing.T) {
			s := testService(t)
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			login := offlineDesktop(t, s)
			conn := desktopSocket(t, s, login)
			chat, err := s.Create(ctx, "one", "private", false)
			if err != nil {
				t.Fatal(err)
			}
			if mode == "temporary" {
				s.DB.Conversation.UpdateOneID(chat.ID).SetTemporary(true).ExecX(ctx)
			}
			exchange := func(conn *websocket.Conn, op string) string {
				t.Helper()
				var frame appwire.DesktopRequest
				if err := wsjson.Read(ctx, conn, &frame); err != nil || frame.Method != "terminal" {
					t.Fatalf("unexpected frame %+v %v", frame, err)
				}
				var req tool.TerminalRequest
				if err := json.Unmarshal(frame.Data, &req); err != nil || req.Op != op || req.ID == "" || req.Input != "" {
					t.Fatalf("terminal operation %+v %v", req, err)
				}
				data, _ := json.Marshal(tool.TerminalFrame{Accepted: true, Running: op == "open"})
				if err := wsjson.Write(ctx, conn, appwire.DesktopResponse{ID: frame.ID, Data: data, More: true}); err != nil {
					t.Fatal(err)
				}
				if err := wsjson.Write(ctx, conn, appwire.DesktopResponse{ID: frame.ID, Offset: int64(len(data))}); err != nil {
					t.Fatal(err)
				}
				return req.ID
			}
			done := make(chan error, 1)
			go func() {
				_, err := s.TerminalAction(ctx, "one", chat.ID, "browser", []byte(`{"op":"open","name":"dev","cwd":"device://`+desktopFixtureID+`/tmp","wait":"none"}`))
				done <- err
			}()
			id := exchange(conn, "open")
			if err := <-done; err != nil {
				t.Fatal(err)
			}
			created := s.DB.HostedTerminal.GetX(ctx, id)
			if created.Alias != desktopFixtureID || created.ConversationID != chat.ID || created.Name != "dev" {
				t.Fatalf("index %v", created)
			}
			if mode != "temporary" {
				s.closeTerminals()
			}
			switch mode {
			case "delete":
				conn.CloseNow()
				for s.Devices.DesktopReady(login.AccountID, login.ClientID, login.ID) {
					if ctx.Err() != nil {
						t.Fatal(ctx.Err())
					}
					time.Sleep(time.Millisecond)
				}
				if err := s.Delete(ctx, "one", chat.ID, false); err != nil {
					t.Fatal(err)
				}
				pending := s.DB.HostedTerminal.GetX(ctx, id)
				if pending.ConversationID != "" || pending.Name != "" || pending.Status != "closing" {
					t.Fatalf("unexpected pending close %v", pending)
				}
				conn = desktopSocket(t, s, login)
				go func() { s.cleanupTerminals(ctx, ""); done <- nil }()
			case "archive":
				go func() {
					_, err := s.Update(ctx, "one", chat.ID, nil, new(true), nil, false)
					done <- err
				}()
			case "temporary":
				go func() { done <- s.DiscardTemporaryConversation(ctx, "one", chat.ID) }()
			}
			if got := exchange(conn, "close"); got != id {
				t.Fatalf("closed %s instead of %s", got, id)
			}
			if err := <-done; err != nil {
				t.Fatal(err)
			}
			if s.DB.TerminalSession.Query().ExistX(ctx) || s.DB.HostedTerminal.Query().ExistX(ctx) {
				t.Fatal("terminal records survived cleanup")
			}
			if mode == "archive" {
				if _, err := s.Update(ctx, "one", chat.ID, nil, new(false), nil, false); err != nil {
					t.Fatal(err)
				}
				out, err := s.TerminalAction(ctx, "one", chat.ID, "browser", []byte(`{"op":"list"}`))
				if err != nil || string(out) != `{"cwd":"local:///mnt","windows":[]}` {
					t.Fatalf("archived terminal restored: %s %v", out, err)
				}
			}
		})
	}
}

func TestLegacyLocalTerminalIsReadOnly(t *testing.T) {
	s := testService(t)
	ctx := t.Context()
	chat := ordinaryTest(t, s)
	const history = "old command output"
	state, err := json.Marshal(map[string]any{"Windows": map[string]any{"legacy": map[string]any{
		"terminal": "legacy", "cols": 80, "rows": 24, "window": 1, "name": "previous", "cwd": "local:///mnt", "running": true, "status": "running", "size": len(history), "History": []byte(history), "Shell": map[string]any{"Busy": true, "Script": "touch replayed"},
	}}})
	if err != nil {
		t.Fatal(err)
	}
	s.DB.TerminalSession.Create().SetID(chat.ID).SetConversationID(chat.ID).SetState(state).ExecX(ctx)
	action := func(input string) (json.RawMessage, error) {
		return s.TerminalAction(ctx, "one", chat.ID, "browser", []byte(input))
	}
	for _, input := range []string{`{"op":"open","command":"touch created"}`, `{"op":"send","window":1,"keys":["touch sent","Enter"]}`} {
		if _, err := action(input); err == nil {
			t.Fatalf("accepted local terminal input: %s", input)
		}
	}
	read := func() {
		t.Helper()
		result, err := action(`{"op":"read","window":1,"offset":0}`)
		if err != nil || !strings.Contains(string(result), history) || !strings.Contains(string(result), `"running":false`) {
			t.Fatalf("saved output: %s, %v", result, err)
		}
	}
	read()
	if _, err := action(`{"op":"restart","window":1}`); err == nil {
		t.Fatal("restarted local terminal")
	}
	s.closeTerminals()
	read()
	if _, err := action(`{"op":"close","window":1}`); err != nil {
		t.Fatal(err)
	}
	if windows, err := action(`{"op":"list"}`); err != nil || string(windows) != `{"cwd":"local:///mnt","windows":[]}` {
		t.Fatalf("terminal list: %s, %v", windows, err)
	}
}
