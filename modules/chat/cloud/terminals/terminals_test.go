package terminals_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"clara/internal/selected/agent/cloud/agenttest"
	turnstate "clara/internal/selected/chat/cloud/turn"
	"clara/internal/selected/devices/cloud"
	"clara/pkg/appwire"
	"clara/pkg/model"
	"clara/pkg/tool/terminal"
	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
)

func exchangeTerminal(t *testing.T, ctx context.Context, conn *websocket.Conn, op string) string {
	t.Helper()
	var frame appwire.DesktopRequest
	if err := wsjson.Read(ctx, conn, &frame); err != nil || frame.Method != "terminal" {
		t.Fatalf("unexpected frame %+v %v", frame, err)
	}
	var req terminal.Request
	if err := json.Unmarshal(frame.Data, &req); err != nil || req.Op != op || req.ID == "" || req.Input != "" {
		t.Fatalf("terminal operation %+v %v", req, err)
	}
	data, _ := json.Marshal(terminal.Frame{Accepted: true, Running: op == "open"})
	if err := wsjson.Write(ctx, conn, appwire.DesktopResponse{ID: frame.ID, Data: data, More: true}); err != nil {
		t.Fatal(err)
	}
	if err := wsjson.Write(ctx, conn, appwire.DesktopResponse{ID: frame.ID, Offset: int64(len(data))}); err != nil {
		t.Fatal(err)
	}
	return req.ID
}

func TestHostedTerminalLifecycle(t *testing.T) {
	for _, mode := range []string{"archive", "delete", "temporary"} {
		t.Run(mode, func(t *testing.T) {
			s := agenttest.New(t)
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			login := agenttest.OfflineDesktop(t, s)
			conn := agenttest.DesktopSocket(t, s, login)
			chat, err := s.Conversations.Create(ctx, "one", "private", false)
			if err != nil {
				t.Fatal(err)
			}
			if mode == "temporary" {
				s.DB.Conversation.UpdateOneID(chat.ID).SetTemporary(true).ExecX(ctx)
			}
			done := make(chan error, 1)
			go func() {
				_, err := s.Terminals.Action(ctx, "one", chat.ID, "browser", []byte(`{"op":"open","name":"dev","cwd":"device://`+agenttest.DesktopFixtureID+`/tmp","wait":"none"}`))
				done <- err
			}()
			id := exchangeTerminal(t, ctx, conn, "open")
			if err := <-done; err != nil {
				t.Fatal(err)
			}
			created := s.DB.HostedTerminal.GetX(ctx, id)
			if created.Alias != agenttest.DesktopFixtureID || created.ConversationID != chat.ID || created.Name != "dev" {
				t.Fatalf("index %v", created)
			}
			if mode != "temporary" {
				s.Terminals.Shutdown()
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
				if err := s.Conversations.Delete(ctx, "one", chat.ID, false); err != nil {
					t.Fatal(err)
				}
				pending := s.DB.HostedTerminal.GetX(ctx, id)
				if pending.ConversationID != "" || pending.Name != "" || pending.Status != "closing" {
					t.Fatalf("unexpected pending close %v", pending)
				}
				conn = agenttest.DesktopSocket(t, s, login)
				go func() { s.Terminals.CleanupTerminals(ctx, ""); done <- nil }()
			case "archive":
				go func() {
					_, err := s.Conversations.Update(ctx, "one", chat.ID, nil, new(true), nil, false)
					done <- err
				}()
			case "temporary":
				go func() { done <- s.Conversations.DiscardTemporaryConversation(ctx, "one", chat.ID) }()
			}
			if got := exchangeTerminal(t, ctx, conn, "close"); got != id {
				t.Fatalf("closed %s instead of %s", got, id)
			}
			if err := <-done; err != nil {
				t.Fatal(err)
			}
			if s.DB.TerminalSession.Query().ExistX(ctx) || s.DB.HostedTerminal.Query().ExistX(ctx) {
				t.Fatal("terminal records survived cleanup")
			}
			if mode == "archive" {
				if _, err := s.Conversations.Update(ctx, "one", chat.ID, nil, new(false), nil, false); err != nil {
					t.Fatal(err)
				}
				out, err := s.Terminals.Action(ctx, "one", chat.ID, "browser", []byte(`{"op":"list"}`))
				if err != nil || string(out) != `{"cwd":"local:///mnt","windows":[]}` {
					t.Fatalf("archived terminal restored: %s %v", out, err)
				}
			}
		})
	}
}

func TestLegacyLocalTerminalIsReadOnly(t *testing.T) {
	s := agenttest.New(t)
	ctx := t.Context()
	chat := agenttest.OrdinaryTest(t, s)
	const history = "old command output"
	state, err := json.Marshal(map[string]any{"Windows": map[string]any{"legacy": map[string]any{
		"terminal": "legacy", "cols": 80, "rows": 24, "window": 1, "name": "previous", "cwd": "local:///mnt", "running": true, "status": "running", "size": len(history), "History": []byte(history), "Shell": map[string]any{"Busy": true, "Script": "touch replayed"},
	}}})
	if err != nil {
		t.Fatal(err)
	}
	s.DB.TerminalSession.Create().SetID(chat.ID).SetConversationID(chat.ID).SetState(state).ExecX(ctx)
	action := func(input string) (json.RawMessage, error) {
		return s.Terminals.Action(ctx, "one", chat.ID, "browser", []byte(input))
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
	s.Terminals.Shutdown()
	read()
	if _, err := action(`{"op":"close","window":1}`); err != nil {
		t.Fatal(err)
	}
	if windows, err := action(`{"op":"list"}`); err != nil || string(windows) != `{"cwd":"local:///mnt","windows":[]}` {
		t.Fatalf("terminal list: %s, %v", windows, err)
	}
}

func TestSingleWindowPendingClose(t *testing.T) {
	s := agenttest.New(t)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	login := agenttest.OfflineDesktop(t, s)
	conn := agenttest.DesktopSocket(t, s, login)
	chat, err := s.Conversations.Create(ctx, "one", "private", false)
	if err != nil {
		t.Fatal(err)
	}
	ctx, monitor := device.MonitorDesktops(ctx, &device.DesktopIdentity{ID: login.ClientID, Session: login.ID})
	action := func(input string) string {
		t.Helper()
		result, err := s.Terminals.Action(ctx, "one", chat.ID, "browser", []byte(input))
		if err != nil {
			t.Fatal(err)
		}
		return string(result)
	}
	done := make(chan error, 1)
	open := func() string {
		t.Helper()
		go func() {
			_, err := s.Terminals.Action(ctx, "one", chat.ID, "browser", []byte(`{"op":"open","cwd":"device://`+login.ClientID+`/tmp","wait":"none"}`))
			done <- err
		}()
		id := exchangeTerminal(t, ctx, conn, "open")
		if err := <-done; err != nil {
			t.Fatal(err)
		}
		return id
	}
	first, other := open(), open()
	if err := s.Terminals.RemovePendingClose(ctx, "one", first); err == nil {
		t.Fatal("removed an active window")
	}
	conn.CloseNow()
	for s.Devices.DesktopReady(login.AccountID, login.ClientID, login.ID) {
		if ctx.Err() != nil {
			t.Fatal(ctx.Err())
		}
		time.Sleep(time.Millisecond)
	}
	monitor.ResetBatch()
	checked := action(`{"op":"close","window":1,"ifIdle":true,"requestId":"check"}`)
	if !strings.Contains(checked, `"busy":true`) || !strings.Contains(checked, `"reconnecting"`) {
		t.Fatal(checked)
	}
	if got := action(`{"op":"list"}`); !strings.Contains(got, first) || !strings.Contains(got, other) {
		t.Fatal(got)
	}
	if failure := monitor.Failure(); failure.Reason != "" {
		t.Fatalf("status refresh would suspend the run: %+v", failure)
	}
	const closeFirst = `{"op":"close","window":1,"requestId":"confirm"}`
	reply := action(closeFirst)
	if !strings.Contains(reply, `"pendingClose":true`) || !strings.Contains(reply, first) || monitor.Failure().Reason != "" {
		t.Fatalf("pending close: %s %+v", reply, monitor.Failure())
	}
	s.Terminals.Shutdown()
	if got := action(closeFirst); got != reply {
		t.Fatalf("lost close receipt: %s", got)
	}
	if got := action(`{"op":"list"}`); strings.Contains(got, first) || !strings.Contains(got, other) {
		t.Fatalf("restored wrong windows: %s", got)
	}
	pending := s.DB.HostedTerminal.GetX(ctx, first)
	if pending.ConversationID != "" || pending.Name != "" || pending.Status != "closing" {
		t.Fatal(pending)
	}
	if waiting, err := s.Terminals.Close(ctx, "one", first); !waiting || err != nil {
		t.Fatalf("offline retry: %v %v", waiting, err)
	}
	conn = agenttest.DesktopSocket(t, s, login)
	go func() { s.Terminals.CleanupTerminals(ctx, ""); done <- nil }()
	if id := exchangeTerminal(t, ctx, conn, "close"); id != first {
		t.Fatalf("closed %s instead of %s", id, first)
	}
	<-done
	if w := s.DB.HostedTerminal.Query().OnlyX(ctx); w.ID != other || w.ConversationID != chat.ID {
		t.Fatalf("lost other terminal: %v", w)
	}

	// The host saw the close but its acknowledgement was lost.
	go func() {
		waiting, err := s.Terminals.Close(ctx, "one", other)
		if err == nil && !waiting {
			t.Error("reported shutdown without acknowledgement")
		}
		done <- err
	}()
	var request appwire.DesktopRequest
	if err := wsjson.Read(ctx, conn, &request); err != nil || request.Method != "terminal" {
		t.Fatalf("close: %+v %v", request, err)
	}
	conn.CloseNow()
	if err := <-done; err != nil || monitor.Failure().Reason != "" {
		t.Fatalf("lost close reply: %v %+v", err, monitor.Failure())
	}
	s.DB.Session.DeleteOneID(login.ID).ExecX(ctx)
	if err := s.Terminals.RemovePendingClose(ctx, "one", other); err != nil {
		t.Fatal(err)
	}
	if err := s.Terminals.RemovePendingClose(ctx, "one", other); err != nil {
		t.Fatal(err)
	}
	s.Terminals.Shutdown()
	s.Terminals.CleanupTerminals(ctx, "")
	if got := action(`{"op":"list"}`); !strings.Contains(got, `"windows":[]`) || s.DB.HostedTerminal.Query().ExistX(ctx) {
		t.Fatalf("resurrected a removed window: %s", got)
	}
}

func TestRemovePendingCloseWhileRetrying(t *testing.T) {
	s := agenttest.New(t)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	login := agenttest.OfflineDesktop(t, s)
	conn := agenttest.DesktopSocket(t, s, login)
	for _, id := range []string{"term_first", "term_second"} {
		s.DB.HostedTerminal.Create().SetAccountID("one").SetID(id).SetScheme("device").SetAlias(login.ClientID).
			SetName("").SetNumber(1).SetStatus("closing").ExecX(ctx)
	}
	done := make(chan struct{})
	go func() { s.Terminals.CleanupTerminals(ctx, ""); close(done) }()
	var frame appwire.DesktopRequest
	var dispatched terminal.Request
	if err := wsjson.Read(ctx, conn, &frame); err != nil || json.Unmarshal(frame.Data, &dispatched) != nil || dispatched.Op != "close" {
		t.Fatalf("first retry: %+v %v", frame, err)
	}
	other := "term_second"
	if dispatched.ID == other {
		other = "term_first"
	}
	// Remove the next entry from the scan, then interrupt the in-flight retry.
	for _, id := range []string{other, dispatched.ID} {
		if err := s.Terminals.RemovePendingClose(ctx, "one", id); err != nil {
			t.Fatal(err)
		}
	}
	select {
	case <-done:
	case <-ctx.Done():
		t.Fatal("retried an already removed window")
	}
	if s.DB.HostedTerminal.Query().ExistX(ctx) {
		t.Fatal("pending entries survived removal")
	}
}

func TestLegacySSHClosureRemainsPending(t *testing.T) {
	s := agenttest.New(t)
	ctx := t.Context()
	s.DB.HostedTerminal.Create().SetAccountID("one").SetID("term_legacy").SetScheme("ssh").SetAlias("work").
		SetName("").SetNumber(1).SetStatus("closing").ExecX(ctx)
	s.Terminals.CleanupTerminals(ctx, "")
	if waiting, err := s.Terminals.Close(ctx, "one", "term_legacy"); err != nil || !waiting {
		t.Fatalf("legacy target: %v %v", waiting, err)
	}
	if err := s.Terminals.RemovePendingClose(ctx, "one", "term_legacy"); err != nil {
		t.Fatal(err)
	}
}

func TestAgentTerminalMonitoring(t *testing.T) {
	s := agenttest.New(t)
	login := agenttest.OfflineDesktop(t, s)
	ctx, monitor := device.MonitorDesktops(t.Context(), &device.DesktopIdentity{ID: login.ClientID, Session: login.ID})
	chat := agenttest.OrdinaryTest(t, s)
	state := `{"Windows":{"term_work":{"terminal":"term_work","window":1,"cwd":"device://` + login.ClientID + `/work","running":true,"status":"running","cols":80,"rows":24}}}`
	s.DB.TerminalSession.Create().SetID(chat.ID).SetConversationID(chat.ID).SetState([]byte(state)).ExecX(ctx)
	manager, err := s.Terminals.ForConversation(ctx, turnstate.Job{Identity: turnstate.Identity{
		Account: "one", Conversation: chat.ID, Kind: "ordinary",
	}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Terminals.Shutdown()
	run := func(op, args string) string {
		t.Helper()
		for _, item := range manager.Tools() {
			if item.Info().Name == "clara__terminal__"+op {
				out, err := item.Run(ctx, model.ToolCall{Input: args, ID: op})
				if err != nil || out.IsError {
					t.Fatalf("%s: %s, %v", op, out.Content, err)
				}
				return out.Content
			}
		}
		t.Fatalf("missing tool %q", op)
		return ""
	}
	if got := run("list", "{}"); !strings.Contains(got, "reconnecting") || monitor.Failure().Reason != "" {
		t.Fatalf("passive refresh: %s %+v", got, monitor.Failure())
	}
	run("read", `{"window":1,"wait":"none"}`)
	if failure := monitor.Failure(); failure.Reason != device.DesktopNotDispatched || failure.Session != login.ID {
		t.Fatalf("explicit device read no longer waits: %+v", failure)
	}
	monitor.ResetBatch()
	if got := run("close", `{"window":1}`); !strings.Contains(got, `"pendingClose":true`) || monitor.Failure().Reason != "" {
		t.Fatalf("agent close: %s %+v", got, monitor.Failure())
	}
}
