package agent

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	ent "clara/ent/cloud"
	"clara/ent/cloud/event"
	"clara/ent/cloud/run"
	"clara/internal/apperror"
	"clara/internal/device"
	"clara/pkg/appwire"
	"clara/pkg/core"
	"clara/pkg/model"
	corefs "clara/pkg/tool/fs"
	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
)

const desktopFixtureID = "ABCD-1234_abcd"

func offlineDesktop(t *testing.T, s *Service) *ent.Session {
	t.Helper()
	s.Devices = &device.Service{DB: s.DB}
	login := s.DB.Session.Create().SetID("fixture-login").SetAccountID("one").SetDesktop(true).SetClientID(desktopFixtureID).
		SetDeviceName("Work").SetPlatform("linux").SaveX(t.Context())
	s.DB.DesktopDevice.Create().SetAccountID("one").SetDeviceID(login.ClientID).SetName("Work").SetLastSeenAt(now()).ExecX(t.Context())
	return login
}

func desktopSocket(t *testing.T, s *Service, login *ent.Session) *websocket.Conn {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	done := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer close(done)
		conn, err := websocket.Accept(w, r, nil)
		if err != nil {
			t.Error(err)
			return
		}
		defer conn.CloseNow()
		s.Devices.ServeDesktop(r.Context(), login, conn, func(context.Context) error { return nil })
	}))
	t.Cleanup(server.Close)
	//nolint:bodyclose // websocket.Dial owns the handshake body, including on failure.
	conn, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(server.URL, "http"), nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.CloseNow(); <-done })
	if err := wsjson.Write(ctx, conn, appwire.DesktopHello{Terminals: true, OutputChunks: true, Home: "/home/work", Shell: "sh"}); err != nil {
		t.Fatal(err)
	}
	var state appwire.DesktopRequest
	if err := wsjson.Read(ctx, conn, &state); err != nil || state.Method != "state" {
		t.Fatalf("handshake %+v %v", state, err)
	}
	for state.Enabled && !s.Devices.DesktopReady(login.AccountID, login.ClientID, login.ID) {
		if ctx.Err() != nil {
			t.Fatal(ctx.Err())
		}
		time.Sleep(time.Millisecond)
	}
	return conn
}

func desktopJob(t *testing.T, s *Service, persistent bool) job {
	t.Helper()
	chat, err := s.Create(t.Context(), "one", "Device recovery", false)
	if err != nil {
		t.Fatal(err)
	}
	if persistent {
		if _, err := s.SetPresentation(t.Context(), "one", chat.ID, Presentation{RuntimeMode: new(core.Persistent)}); err != nil {
			t.Fatal(err)
		}
	}
	s.DB.Conversation.UpdateOneID(chat.ID).SetCwd("device://" + desktopFixtureID + "/home/work").ExecX(t.Context())
	submitTest(t, s, chat.ID, "write on the device", "steer")
	return nextJob(t, s, chat.ID)
}

func desktopCall(t *testing.T) model.StreamResponse {
	return knowledgeFixtureCall(t, "shell", map[string]any{"command": "echo once >> log"})
}

func TestDesktopPersistentWait(t *testing.T) {
	for _, mode := range []string{"resume", "stop", "replacement", "steer", "ordinary"} {
		t.Run(mode, func(t *testing.T) {
			s := testService(t)
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			login := offlineDesktop(t, s)
			j := desktopJob(t, s, mode != "ordinary")
			language := &capturedPromptModel{reply: func(ctx context.Context, call model.Call, step int) (model.StreamResponse, error) {
				if step == 1 {
					return desktopCall(t), nil
				}
				if step == 2 {
					requirePromptText(t, promptJSON(call.Prompt), device.DesktopNotDispatched)
					switch mode {
					case "resume":
						requirePromptText(t, promptJSON(call.Prompt), "original device")
						return desktopCall(t), nil
					case "steer":
						requirePromptText(t, promptJSON(call.Prompt), "cancel this device task")
					}
				}
				if promptTool(call, "report_verification") {
					return webFixtureCall("report_verification", `{"status":"passed","evidence":"done"}`), nil
				}
				return residentTextStream("done"), nil
			}}
			s.Model = language
			if err := s.run(ctx, j); err != nil {
				t.Fatal(err)
			}
			row := s.DB.Run.GetX(ctx, j.turn)
			if mode == "ordinary" {
				if row.State != run.StateCompleted || row.WaitingDeviceID != "" {
					t.Fatalf("ordinary run %+v", row)
				}
				return
			}
			if row.State != run.StateRunning || row.WaitingDeviceID != login.ClientID || row.WaitingDeviceSession != login.ID || len(language.calls) != 1 {
				t.Fatalf("not waiting %+v calls %d", row, len(language.calls))
			}
			if active, err := activeRunCount(ctx, s.DB.Client, "one"); err != nil || active != 0 {
				t.Fatalf("waiting run used a slot %d, %v", active, err)
			}
			if err := s.run(ctx, j); err != nil || len(language.calls) != 1 {
				t.Fatalf("offline dispatch %d, %v", len(language.calls), err)
			}
			want := run.StateCompleted
			switch mode {
			case "resume":
				if err := s.Devices.SetDesktopEnabled(ctx, "one", login.ClientID, false); err != nil {
					t.Fatal(err)
				}
				desktopSocket(t, s, login)
				if err := s.run(ctx, j); err != nil || len(language.calls) != 1 {
					t.Fatalf("resumed paused device %d: %v", len(language.calls), err)
				}
				if err := s.Devices.SetDesktopEnabled(ctx, "one", login.ClientID, true); err != nil {
					t.Fatal(err)
				}
				conn := desktopSocket(t, s, login)
				replied := make(chan error, 1)
				go func() {
					var request appwire.DesktopRequest
					if err := wsjson.Read(ctx, conn, &request); err != nil {
						replied <- err
						return
					}
					if request.Method != "exec" || request.Path != "/home/work" || request.Command != "echo once >> log" {
						t.Errorf("changed request %+v", request)
					}
					replied <- wsjson.Write(ctx, conn, appwire.DesktopResponse{ID: request.ID})
				}()
				if err := s.run(ctx, j); err != nil {
					t.Fatal(err)
				}
				if err := <-replied; err != nil {
					t.Fatal(err)
				}
			case "replacement":
				s.DB.Session.DeleteOneID(login.ID).ExecX(ctx)
				s.DB.Session.Create().SetID("replacement").SetAccountID("one").SetDesktop(true).SetClientID(login.ClientID).SetDeviceName("Work").SetPlatform("linux").ExecX(ctx)
				want = run.StateStopped
			case "stop":
				if err := s.Stop(ctx, "one", j.conversation, false, j.turn); err != nil {
					t.Fatal(err)
				}
				desktopSocket(t, s, login)
				want = run.StateStopped
			case "steer":
				submitTest(t, s, j.conversation, "cancel this device task", "steer")
			}
			if err := s.run(ctx, j); err != nil {
				t.Fatal(err)
			}
			row = s.DB.Run.GetX(ctx, j.turn)
			if row.State != want || row.WaitingDeviceID != "" || row.WaitingDeviceSession != "" || want == run.StateStopped && len(language.calls) != 1 {
				t.Fatalf("unexpected terminal state %+v, calls %d", row, len(language.calls))
			}
		})
	}
}

func TestDesktopUnknownPreservesEvidence(t *testing.T) {
	for _, mode := range []string{"disconnect", "stop", "pause"} {
		t.Run(mode, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			s := testService(t)
			login := offlineDesktop(t, s)
			conn := desktopSocket(t, s, login)
			j := desktopJob(t, s, true)
			language := &capturedPromptModel{reply: func(_ context.Context, _ model.Call, step int) (model.StreamResponse, error) {
				if step != 1 {
					t.Errorf("replayed unknown operation")
					return nil, context.Canceled
				}
				return desktopCall(t), nil
			}}
			s.Model = language
			active, stop, ok := s.acquire(ctx, j)
			if !ok {
				t.Fatal("acquire")
			}
			done := make(chan error, 1)
			go func() { err := s.run(active, j); s.release(j, stop); done <- err }()
			var req appwire.DesktopRequest
			if err := wsjson.Read(ctx, conn, &req); err != nil || req.Method != "exec" {
				t.Fatalf("request %+v, %v", req, err)
			}
			if err := wsjson.Write(ctx, conn, appwire.DesktopResponse{ID: req.ID, More: true, Data: []byte("partial output")}); err != nil {
				t.Fatal(err)
			}
			switch mode {
			case "disconnect":
				conn.CloseNow()
			case "stop":
				if err := s.Stop(ctx, "one", j.conversation, false, j.turn); err != nil {
					t.Fatal(err)
				}
			case "pause":
				if err := s.Devices.SetDesktopEnabled(ctx, "one", login.ClientID, false); err != nil {
					t.Fatal(err)
				}
			}
			if err := <-done; err != nil && mode != "stop" {
				t.Fatal(err)
			}
			row := s.DB.Run.GetX(ctx, j.turn)
			_, detail := apperror.Decode(row.Error)
			if row.State != run.StateInterrupted || row.Acknowledged || detail.Reason != device.DesktopOutcomeUnknown {
				t.Fatalf("lost uncertainty %+v %v", row, detail)
			}
			if mode == "disconnect" {
				seq := s.DB.Event.Query().Where(event.TurnIDEQ(j.turn), event.KindEQ("tool.call")).OnlyIDX(ctx)
				_, out, more, err := s.ToolCallPage(ctx, j.account, j.conversation, seq, 0)
				if err != nil || more || !out.Incomplete || out.Detail != "partial output" || !strings.Contains(out.Preview, device.DesktopOutcomeUnknown) {
					t.Fatalf("lost partial command evidence: %+v, %v", out, err)
				}
			}
			desktopSocket(t, s, login)
			if err := s.run(ctx, j); err != nil || len(language.calls) != 1 {
				t.Fatalf("replayed %d, %v", len(language.calls), err)
			}
			wake, unwatch := s.DB.WatchAccountActivity("one")
			defer unwatch()
			if err := s.ConfirmInterrupted(ctx, "one", j.conversation, j.turn); err != nil {
				t.Fatal(err)
			}
			if !s.DB.Run.GetX(ctx, j.turn).Acknowledged {
				t.Fatal("unconfirmed")
			}
			select {
			case <-wake:
			default:
				t.Fatal("no account activity after confirmation")
			}
		})
	}
}

func TestDesktopFileDispatchEvidence(t *testing.T) {
	s := testService(t)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	login := offlineDesktop(t, s)
	requireReason := func(err error, reason string) {
		t.Helper()
		detail, ok := apperror.Details(err)
		if !ok || detail.Reason != reason {
			t.Fatalf("want %v, got %v, %v", reason, detail, err)
		}
	}
	_, _, err := s.Devices.DesktopFiles(ctx, "one", login.ClientID)
	requireReason(err, device.DesktopNotDispatched)
	conn := desktopSocket(t, s, login)
	conn.SetReadLimit(2 * appwire.DesktopChunkSize)
	files, closeFiles, err := s.Devices.DesktopFiles(ctx, "one", login.ClientID)
	if err != nil {
		t.Fatal(err)
	}
	defer closeFiles()
	done := make(chan error, 1)
	go func() {
		_, err := files.WriteFile(ctx, "/home/work/test", make([]byte, appwire.DesktopChunkSize+1), corefs.WriteOptions{})
		done <- err
	}()
	var frame appwire.DesktopRequest
	if err := wsjson.Read(ctx, conn, &frame); err != nil || !frame.More || frame.Method != "write" {
		t.Fatalf("first write frame %v %v", frame.More, err)
	}
	conn.CloseNow()
	requireReason(<-done, device.DesktopOutcomeUnknown)
	replacement := desktopSocket(t, s, login)
	_, err = files.Stat(ctx, "/home/work/test")
	requireReason(err, device.DesktopNotDispatched)
	current, closeCurrent, err := s.Devices.DesktopFiles(ctx, "one", login.ClientID)
	if err != nil {
		t.Fatal(err)
	}
	defer closeCurrent()
	go func() {
		_, err := current.Stat(ctx, "/home/work/test")
		done <- err
	}()
	frame = appwire.DesktopRequest{}
	if err := wsjson.Read(ctx, replacement, &frame); err != nil || frame.Method != "stat" {
		t.Fatalf("unexpected replay %s %v", frame.Method, err)
	}
	replacement.CloseNow()
	requireReason(<-done, device.DesktopReadIncomplete)
}

func TestDesktopHeartbeatUnknownRequiresConfirmation(t *testing.T) {
	s, chat, at := testAgentTickOwner(t)
	s.DB.Conversation.UpdateOneID(chat.ID).SetCwd("device://" + desktopFixtureID + "/home/work").ExecX(t.Context())
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	login := offlineDesktop(t, s)
	conn := desktopSocket(t, s, login)
	claim := requireTickClaim(t, s, "tick-desktop", at+s.Limits().TickInterval.Milliseconds())
	s.Model = &capturedPromptModel{reply: func(_ context.Context, _ model.Call, _ int) (model.StreamResponse, error) {
		return desktopCall(t), nil
	}}
	done := make(chan struct{})
	go func() { defer close(done); s.executeAgentTick(ctx, ctx, claim) }()
	var frame appwire.DesktopRequest
	if err := wsjson.Read(ctx, conn, &frame); err != nil || frame.Method != "exec" {
		t.Fatalf("expected device command %s %v", frame.Method, err)
	}
	pending := s.DB.Run.GetX(ctx, claim.input.ID)
	if _, detail := apperror.Decode(pending.Error); detail.Reason != device.DesktopOutcomeUnknown {
		t.Fatalf("device received command before recovery marker was durable: %s", pending.Error)
	}
	conn.CloseNow()
	<-done
	row := s.DB.Run.GetX(ctx, claim.input.ID)
	if row.State != run.StateInterrupted || row.Acknowledged {
		t.Fatalf("unverified operation was cleared: %s", row.State)
	}
	if next, err := s.claimAgentTick(ctx, "one", "too-soon", at+2*s.Limits().TickInterval.Milliseconds()); err != nil || next != nil {
		t.Fatalf("blocked heartbeat promoted %v %v", next, err)
	}
	if err := s.ConfirmInterrupted(ctx, "one", chat.ID, row.ID); err != nil {
		t.Fatal(err)
	}
	requireTickClaim(t, s, "after-confirmation", at+2*s.Limits().TickInterval.Milliseconds())
}

func TestDesktopHeartbeatRecoveryKeepsUnknownOutcome(t *testing.T) {
	s, _, at := testAgentTickOwner(t)
	ctx := t.Context()
	claim := requireTickClaim(t, s, "tick-restart-device", at+s.Limits().TickInterval.Milliseconds())
	s.DB.Run.UpdateOneID(claim.input.ID).SetError(desktopUnknownStatus()).ExecX(ctx)
	if err := s.recoverAgentTicks(ctx, at+s.Limits().TickInterval.Milliseconds()+1); err != nil {
		t.Fatal(err)
	}
	row := s.DB.Run.GetX(ctx, claim.input.ID)
	if row.State != run.StateInterrupted || row.Acknowledged || s.DB.AgentTickRun.GetX(ctx, claim.runID).Reason != device.DesktopOutcomeUnknown {
		t.Fatalf("device result lost on restart %s", row.State)
	}
}

func TestDesktopHeartbeatAcknowledgementClearsMarker(t *testing.T) {
	s, chat, at := testAgentTickOwner(t)
	s.DB.Conversation.UpdateOneID(chat.ID).SetCwd("device://" + desktopFixtureID + "/home/work").ExecX(t.Context())
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	login := offlineDesktop(t, s)
	conn := desktopSocket(t, s, login)
	claim := requireTickClaim(t, s, "acknowledged", at+s.Limits().TickInterval.Milliseconds())
	s.Model = &capturedPromptModel{reply: func(ctx context.Context, _ model.Call, step int) (model.StreamResponse, error) {
		if step == 1 {
			return desktopCall(t), nil
		}
		if s.DB.Run.GetX(ctx, claim.input.ID).Error != "" {
			t.Error("acknowledged operation retained the crash marker")
		}
		return residentTextStream("done"), nil
	}}
	done := make(chan struct{})
	go func() { defer close(done); s.executeAgentTick(ctx, ctx, claim) }()
	var req appwire.DesktopRequest
	if err := wsjson.Read(ctx, conn, &req); err != nil || req.Method != "exec" {
		t.Fatalf("expected command, got %s %v", req.Method, err)
	}
	if err := wsjson.Write(ctx, conn, appwire.DesktopResponse{ID: req.ID}); err != nil {
		t.Fatal(err)
	}
	<-done
	row := s.DB.Run.GetX(ctx, claim.input.ID)
	if row.State != run.StateCompleted || row.Error != "" || !row.Acknowledged {
		t.Fatalf("acknowledged heartbeat: %v", row)
	}
}

func TestDesktopHeartbeatOverlappingEffects(t *testing.T) {
	s, _, at := testAgentTickOwner(t)
	ctx := t.Context()
	claim := requireTickClaim(t, s, "overlapping-effects", at+s.Limits().TickInterval.Milliseconds())
	mark := s.tickDesktopMarker(job{turn: claim.input.ID})
	for _, begin := range []bool{true, true, false} {
		if err := mark(ctx, begin); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.finishAgentTick(ctx, claim, tickResidentResult{}, context.Canceled, at+1); err != nil {
		t.Fatal(err)
	}
	row := s.DB.Run.GetX(ctx, claim.input.ID)
	if _, detail := apperror.Decode(row.Error); detail.Reason != device.DesktopOutcomeUnknown || row.Acknowledged || row.State != run.StateInterrupted {
		t.Fatalf("cancellation hid an unresolved effect: %+v", row)
	}
	if err := mark(ctx, false); err == nil {
		t.Fatal("late response changed an interrupted run")
	}
}
