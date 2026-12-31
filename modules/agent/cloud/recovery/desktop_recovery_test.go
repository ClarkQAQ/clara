package recovery_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"clara/ent/cloud/event"
	"clara/ent/cloud/run"
	"clara/internal/apperror"
	"clara/internal/selected/agent/cloud"
	"clara/internal/selected/agent/cloud/agenttest"
	chats "clara/internal/selected/chat/cloud"
	"clara/internal/selected/chat/cloud/checkpoint"
	runevents "clara/internal/selected/chat/cloud/events"
	"clara/internal/selected/chat/cloud/host"
	turnstate "clara/internal/selected/chat/cloud/turn"
	"clara/internal/selected/devices/cloud"
	"clara/pkg/appwire"
	"clara/pkg/core"
	"clara/pkg/model"
	corefs "clara/pkg/tool/fs"
	"github.com/coder/websocket/wsjson"
)

func desktopJob(t *testing.T, s *agent.Service, persistent bool) turnstate.Job {
	t.Helper()
	chat, err := s.Conversations.Create(t.Context(), "one", "Device recovery", false)
	if err != nil {
		t.Fatal(err)
	}
	if persistent {
		if _, err := s.Conversations.SetPresentation(t.Context(), "one", chat.ID, chats.Presentation{RuntimeMode: new(core.Persistent)}); err != nil {
			t.Fatal(err)
		}
	}
	s.DB.Conversation.UpdateOneID(chat.ID).SetCwd("device://" + agenttest.DesktopFixtureID + "/home/work").ExecX(t.Context())
	agenttest.SubmitTest(t, s, chat.ID, "write on the device", "steer")
	return agenttest.NextJob(t, s, chat.ID)
}

func desktopCall(t *testing.T) model.StreamResponse {
	return agenttest.KnowledgeFixtureCall(t, "shell", map[string]any{"command": "echo once >> log"})
}

func TestDesktopPersistentWait(t *testing.T) {
	for _, mode := range []string{"resume", "stop", "replacement", "steer", "ordinary"} {
		t.Run(mode, func(t *testing.T) {
			s := agenttest.New(t)
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			login := agenttest.OfflineDesktop(t, s)
			j := desktopJob(t, s, mode != "ordinary")
			language := &agenttest.CapturedPromptModel{Reply: func(ctx context.Context, call model.Call, step int) (model.StreamResponse, error) {
				if step == 1 {
					return desktopCall(t), nil
				}
				if step == 2 {
					agenttest.RequirePromptText(t, host.PromptJSON(call.Prompt), device.DesktopNotDispatched)
					switch mode {
					case "resume":
						agenttest.RequirePromptText(t, host.PromptJSON(call.Prompt), "original device")
						return desktopCall(t), nil
					case "steer":
						agenttest.RequirePromptText(t, host.PromptJSON(call.Prompt), "cancel this device task")
					}
				}
				if agenttest.PromptTool(call, "clara__verification__report") {
					return agenttest.WebFixtureCall("clara__verification__report", `{"status":"passed","evidence":"done"}`), nil
				}
				return agenttest.ResidentTextStream("done"), nil
			}}
			s.Model = language
			if err := s.Execution.Run(ctx, j); err != nil {
				t.Fatal(err)
			}
			row := s.DB.Run.GetX(ctx, j.Turn)
			if mode == "ordinary" {
				if row.State != run.StateCompleted || row.WaitingDeviceID != "" {
					t.Fatalf("ordinary run %+v", row)
				}
				return
			}
			if row.State != run.StateRunning || row.WaitingDeviceID != login.ClientID || row.WaitingDeviceSession != login.ID || len(language.Calls) != 1 {
				t.Fatalf("not waiting %+v calls %d", row, len(language.Calls))
			}
			if active, err := runevents.ActiveRunCount(ctx, s.DB.Client, "one"); err != nil || active != 0 {
				t.Fatalf("waiting run used a slot %d, %v", active, err)
			}
			if err := s.Execution.Run(ctx, j); err != nil || len(language.Calls) != 1 {
				t.Fatalf("offline dispatch %d, %v", len(language.Calls), err)
			}
			want := run.StateCompleted
			switch mode {
			case "resume":
				if err := s.Devices.SetDesktopEnabled(ctx, "one", login.ClientID, false); err != nil {
					t.Fatal(err)
				}
				agenttest.DesktopSocket(t, s, login)
				if err := s.Execution.Run(ctx, j); err != nil || len(language.Calls) != 1 {
					t.Fatalf("resumed paused device %d: %v", len(language.Calls), err)
				}
				if err := s.Devices.SetDesktopEnabled(ctx, "one", login.ClientID, true); err != nil {
					t.Fatal(err)
				}
				conn := agenttest.DesktopSocket(t, s, login)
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
				if err := s.Execution.Run(ctx, j); err != nil {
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
				if err := s.Conversations.Stop(ctx, "one", j.Conversation, false, j.Turn); err != nil {
					t.Fatal(err)
				}
				agenttest.DesktopSocket(t, s, login)
				want = run.StateStopped
			case "steer":
				agenttest.SubmitTest(t, s, j.Conversation, "cancel this device task", "steer")
			}
			if err := s.Execution.Run(ctx, j); err != nil {
				t.Fatal(err)
			}
			row = s.DB.Run.GetX(ctx, j.Turn)
			if row.State != want || row.WaitingDeviceID != "" || row.WaitingDeviceSession != "" || want == run.StateStopped && len(language.Calls) != 1 {
				t.Fatalf("unexpected terminal state %+v, calls %d", row, len(language.Calls))
			}
		})
	}
}

func TestDesktopUnknownPreservesEvidence(t *testing.T) {
	for _, mode := range []string{"disconnect", "stop", "pause"} {
		t.Run(mode, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			s := agenttest.New(t)
			login := agenttest.OfflineDesktop(t, s)
			conn := agenttest.DesktopSocket(t, s, login)
			j := desktopJob(t, s, true)
			language := &agenttest.CapturedPromptModel{Reply: func(_ context.Context, _ model.Call, step int) (model.StreamResponse, error) {
				if step != 1 {
					t.Errorf("replayed unknown operation")
					return nil, context.Canceled
				}
				return desktopCall(t), nil
			}}
			s.Model = language
			active, stop, ok := s.Scheduler.Acquire(ctx, j.Identity)
			if !ok {
				t.Fatal("acquire")
			}
			done := make(chan error, 1)
			go func() { err := s.Execution.Run(active, j); s.Scheduler.Release(j.Identity, stop); done <- err }()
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
				if err := s.Conversations.Stop(ctx, "one", j.Conversation, false, j.Turn); err != nil {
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
			row := s.DB.Run.GetX(ctx, j.Turn)
			_, detail := apperror.Decode(row.Error)
			if row.State != run.StateInterrupted || row.Acknowledged || detail.Reason != device.DesktopOutcomeUnknown {
				t.Fatalf("lost uncertainty %+v %v", row, detail)
			}
			if mode == "disconnect" {
				seq := s.DB.Event.Query().Where(event.TurnIDEQ(j.Turn), event.KindEQ("tool.call")).OnlyIDX(ctx)
				_, out, more, err := s.Inspection.ToolCallPage(ctx, j.Account, j.Conversation, seq, 0)
				if err != nil || more || !out.Incomplete || out.Detail != "partial output" || !strings.Contains(out.Preview, device.DesktopOutcomeUnknown) {
					t.Fatalf("lost partial command evidence: %+v, %v", out, err)
				}
			}
			agenttest.DesktopSocket(t, s, login)
			if err := s.Execution.Run(ctx, j); err != nil || len(language.Calls) != 1 {
				t.Fatalf("replayed %d, %v", len(language.Calls), err)
			}
			wake, unwatch := s.DB.WatchAccountActivity("one")
			defer unwatch()
			if err := s.Conversations.ConfirmInterrupted(ctx, "one", j.Conversation, j.Turn); err != nil {
				t.Fatal(err)
			}
			if !s.DB.Run.GetX(ctx, j.Turn).Acknowledged {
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
	s := agenttest.New(t)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	login := agenttest.OfflineDesktop(t, s)
	requireReason := func(err error, reason string) {
		t.Helper()
		detail, ok := apperror.Details(err)
		if !ok || detail.Reason != reason {
			t.Fatalf("want %v, got %v, %v", reason, detail, err)
		}
	}
	_, _, err := s.Devices.DesktopFiles(ctx, "one", login.ClientID)
	requireReason(err, device.DesktopNotDispatched)
	conn := agenttest.DesktopSocket(t, s, login)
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
	replacement := agenttest.DesktopSocket(t, s, login)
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
	s, chat, at := agenttest.TestAgentTickOwner(t)
	s.DB.Conversation.UpdateOneID(chat.ID).SetCwd("device://" + agenttest.DesktopFixtureID + "/home/work").ExecX(t.Context())
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	login := agenttest.OfflineDesktop(t, s)
	conn := agenttest.DesktopSocket(t, s, login)
	claim := agenttest.RequireTickClaim(t, s, "tick-desktop", at+s.Limits().TickInterval.Milliseconds())
	s.Model = &agenttest.CapturedPromptModel{Reply: func(_ context.Context, _ model.Call, _ int) (model.StreamResponse, error) {
		return desktopCall(t), nil
	}}
	done := make(chan struct{})
	go func() { defer close(done); s.Ticks.ExecuteAgentTick(ctx, ctx, claim) }()
	var frame appwire.DesktopRequest
	if err := wsjson.Read(ctx, conn, &frame); err != nil || frame.Method != "exec" {
		t.Fatalf("expected device command %s %v", frame.Method, err)
	}
	pending := s.DB.Run.GetX(ctx, claim.Input.ID)
	if _, detail := apperror.Decode(pending.Error); detail.Reason != device.DesktopOutcomeUnknown {
		t.Fatalf("device received command before recovery marker was durable: %s", pending.Error)
	}
	conn.CloseNow()
	<-done
	row := s.DB.Run.GetX(ctx, claim.Input.ID)
	if row.State != run.StateInterrupted || row.Acknowledged {
		t.Fatalf("unverified operation was cleared: %s", row.State)
	}
	if next, err := s.Ticks.ClaimAgentTick(ctx, "one", "too-soon", at+2*s.Limits().TickInterval.Milliseconds()); err != nil || next != nil {
		t.Fatalf("blocked heartbeat promoted %v %v", next, err)
	}
	if err := s.Conversations.ConfirmInterrupted(ctx, "one", chat.ID, row.ID); err != nil {
		t.Fatal(err)
	}
	agenttest.RequireTickClaim(t, s, "after-confirmation", at+2*s.Limits().TickInterval.Milliseconds())
}

func TestDesktopHeartbeatRecoveryKeepsUnknownOutcome(t *testing.T) {
	s, _, at := agenttest.TestAgentTickOwner(t)
	ctx := t.Context()
	claim := agenttest.RequireTickClaim(t, s, "tick-restart-device", at+s.Limits().TickInterval.Milliseconds())
	s.DB.Run.UpdateOneID(claim.Input.ID).SetError(checkpoint.DesktopUnknownStatus()).ExecX(ctx)
	if err := s.Ticks.RecoverAgentTicks(ctx, at+s.Limits().TickInterval.Milliseconds()+1); err != nil {
		t.Fatal(err)
	}
	row := s.DB.Run.GetX(ctx, claim.Input.ID)
	if row.State != run.StateInterrupted || row.Acknowledged || s.DB.AgentTickRun.GetX(ctx, claim.RunID).Reason != device.DesktopOutcomeUnknown {
		t.Fatalf("device result lost on restart %s", row.State)
	}
}

func TestDesktopHeartbeatAcknowledgementClearsMarker(t *testing.T) {
	s, chat, at := agenttest.TestAgentTickOwner(t)
	s.DB.Conversation.UpdateOneID(chat.ID).SetCwd("device://" + agenttest.DesktopFixtureID + "/home/work").ExecX(t.Context())
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	login := agenttest.OfflineDesktop(t, s)
	conn := agenttest.DesktopSocket(t, s, login)
	claim := agenttest.RequireTickClaim(t, s, "acknowledged", at+s.Limits().TickInterval.Milliseconds())
	s.Model = &agenttest.CapturedPromptModel{Reply: func(ctx context.Context, _ model.Call, step int) (model.StreamResponse, error) {
		if step == 1 {
			return desktopCall(t), nil
		}
		if s.DB.Run.GetX(ctx, claim.Input.ID).Error != "" {
			t.Error("acknowledged operation retained the crash marker")
		}
		return agenttest.ResidentTextStream("done"), nil
	}}
	done := make(chan struct{})
	go func() { defer close(done); s.Ticks.ExecuteAgentTick(ctx, ctx, claim) }()
	var req appwire.DesktopRequest
	if err := wsjson.Read(ctx, conn, &req); err != nil || req.Method != "exec" {
		t.Fatalf("expected command, got %s %v", req.Method, err)
	}
	if err := wsjson.Write(ctx, conn, appwire.DesktopResponse{ID: req.ID}); err != nil {
		t.Fatal(err)
	}
	<-done
	row := s.DB.Run.GetX(ctx, claim.Input.ID)
	if row.State != run.StateCompleted || row.Error != "" || !row.Acknowledged {
		t.Fatalf("acknowledged heartbeat: %v", row)
	}
}

func TestDesktopHeartbeatOverlappingEffects(t *testing.T) {
	s, _, at := agenttest.TestAgentTickOwner(t)
	ctx := t.Context()
	claim := agenttest.RequireTickClaim(t, s, "overlapping-effects", at+s.Limits().TickInterval.Milliseconds())
	mark := s.Execution.TickDesktopMarker(turnstate.Job{Identity: turnstate.Identity{Turn: claim.Input.ID}})
	for _, begin := range []bool{true, true, false} {
		if err := mark(ctx, begin); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.Ticks.FinishAgentTick(ctx, claim, turnstate.TickResidentResult{}, context.Canceled, at+1); err != nil {
		t.Fatal(err)
	}
	row := s.DB.Run.GetX(ctx, claim.Input.ID)
	if _, detail := apperror.Decode(row.Error); detail.Reason != device.DesktopOutcomeUnknown || row.Acknowledged || row.State != run.StateInterrupted {
		t.Fatalf("cancellation hid an unresolved effect: %+v", row)
	}
	if err := mark(ctx, false); err == nil {
		t.Fatal("late response changed an interrupted run")
	}
}
