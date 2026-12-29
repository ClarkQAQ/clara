package agent

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	ent "clara/ent/cloud"
	"clara/ent/cloud/event"
	"clara/ent/cloud/run"
	"clara/pkg/core"
	"clara/pkg/model"
	"clara/pkg/tool"
)

func TestTurnRuntimeSnapshot(t *testing.T) {
	s := testService(t)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	s.Model = Demo{}
	chat, err := s.Create(ctx, "one", "team", false)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Blobs.Write(ctx, "one", "/team-notes.txt", []byte("notes"), 0600, false, false); err != nil {
		t.Fatal(err)
	}
	set := func(mode string) {
		if _, err := s.SetPresentation(ctx, "one", chat.ID, Presentation{RuntimeMode: &mode}); err != nil {
			t.Fatal(err)
		}
	}
	set(core.Swarm)
	submitTest(t, s, chat.ID, "SWARM_TEAM_TEST", "steer")
	set(core.Persistent)
	if _, err := s.Submit(ctx, "one", chat.ID, SubmitInput{Text: "SWARM_TEAM_TEST", Mode: "queue", RequestID: "persistent-team"}); err != nil {
		t.Fatal(err)
	}
	set(core.Swarm)
	if _, err := s.Submit(ctx, "one", chat.ID, SubmitInput{Text: "SWARM_TEAM_TEST", Mode: "queue", RequestID: "second-swarm-team"}); err != nil {
		t.Fatal(err)
	}
	set("")
	for _, mode := range []string{core.Swarm, core.Persistent, core.Swarm} {
		if err := s.promoteQueues(ctx); err != nil {
			t.Fatal(err)
		}
		j := nextJob(t, s, chat.ID)
		if j.runtimeMode != mode {
			t.Fatalf("job mode %q, want %q", j.runtimeMode, mode)
		}
		if err := s.run(ctx, j); err != nil {
			t.Fatal(err)
		}
		current, err := s.DB.Run.Get(ctx, j.turn)
		if err != nil || current.State != run.StateCompleted {
			t.Fatalf("run %+v: %v", current, err)
		}
		events, err := s.DB.Event.Query().Where(event.TurnIDEQ(j.turn), event.KindEQ("team.detail")).Order(ent.Asc(event.FieldID)).All(ctx)
		if err != nil {
			t.Fatal(err)
		}
		workers := 0
		sent, output, reported, verified := false, false, false, false
		for _, row := range events {
			var e tool.TaskEvent
			if err := json.Unmarshal([]byte(row.Body), &e); err != nil {
				t.Fatal(err)
			}
			if e.Role == "verifier" {
				if mode != core.Persistent || workers != 3 {
					t.Fatalf("%s started verification after %d workers", mode, workers)
				}
				if e.Kind == "tool" && e.Tool == "codemode" && strings.Contains(e.Text, "tools.report_verification(") {
					reported = true
				}
				verified = verified || e.Kind == "completed"
				continue
			}
			sent = sent || e.Kind == "message"
			output = output || e.Kind == "result" && e.Tool == "codemode" && strings.Contains(e.Text, "team-notes.txt")
			if e.Kind == "completed" {
				workers++
			}
		}
		if workers != 3 || !sent || !output || reported != (mode == core.Persistent) || verified != reported {
			t.Fatalf("%s: workers=%d, message=%t, output=%t, reported=%t, verified=%t", mode, workers, sent, output, reported, verified)
		}
	}
}

func TestPersistentRevisionAndSleep(t *testing.T) {
	s := testService(t)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	chat, err := s.Create(ctx, "one", "test", false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.SetPresentation(ctx, "one", chat.ID, Presentation{RuntimeMode: new(core.Persistent)}); err != nil {
		t.Fatal(err)
	}
	submitTest(t, s, chat.ID, "goal", "steer")
	j := nextJob(t, s, chat.ID)
	s.Model = &capturedPromptModel{reply: func(_ context.Context, call model.Call, step int) (model.StreamResponse, error) {
		policy := promptLayerText(call, model.MessageRoleDeveloper)
		effort := call.ProviderOptions.ReasoningEffort
		if step == 2 || step == 5 {
			if effort != nil {
				t.Errorf("verifier request %d overrode default effort with %q", step, *effort)
			}
			checkDirectTools(t, call, "codemode", "read", "shell")
			if !promptTool(call, "report_verification") || promptTool(call, "handoff") {
				t.Error("verifier needs a script-only verdict tool and no handoff")
			}
			requirePromptText(t, policy, "Independently verify", "<codemode>", "tools.pwd(")
			requirePromptText(t, promptLayerText(call, model.MessageRoleUser), "tools.report_verification(")
			if strings.Contains(policy, "Active workflows:") {
				t.Error("verifier inherited the parent workflows")
			}
		} else {
			if effort == nil || *effort != "high" {
				t.Errorf("main request %d did not use maximum effort: %v", step, effort)
			}
			requirePromptText(t, policy, "Active workflows: swarm, persistent")
			if promptTool(call, "report_verification") {
				t.Error("parent received the verifier's verdict tool")
			}
		}
		switch step {
		case 1:
			return residentTextStream("unverified answer"), nil
		case 2:
			input, _ := json.Marshal(map[string]string{"code": `const schema = JSON.stringify(await api("report_verification"))
if (!schema.includes("delay_ms") || !schema.includes("evidence")) throw new Error("missing verdict contract")
return await tools.report_verification({status:"needs_work", evidence:"test the edge case"})`})
			return webFixtureCall("codemode", string(input)), nil
		case 3:
			if !strings.Contains(promptJSON(call.Prompt), "test the edge case") {
				t.Error("feedback missing")
			}
			return residentPartsStream(fixtureToolCall("wait", "sleep", `{"duration_ms":50000,"reason":"test"}`), model.StreamPart{Type: model.StreamPartTypeFinish, FinishReason: model.FinishReasonToolCalls}), nil
		case 4:
			return residentTextStream("verified answer"), nil
		case 5:
			return webFixtureCall("report_verification", `{"status":"passed","evidence":"verified"}`), nil
		default:
			return nil, context.Canceled
		}
	}}
	if err := s.run(ctx, j); err != nil {
		t.Fatal(err)
	}
	current, err := s.DB.Run.Get(ctx, j.turn)
	if err != nil || current.WakeAt <= now() || current.State != run.StateRunning {
		t.Fatalf("expected suspended run %v: %v", current, err)
	}
	submitTest(t, s, chat.ID, "wake up", "steer")
	if current = s.DB.Run.GetX(ctx, j.turn); current.WakeAt != 0 {
		t.Fatal("steering did not wake run")
	}
	if err := s.run(ctx, j); err != nil {
		t.Fatal(err)
	}
	current = s.DB.Run.GetX(ctx, j.turn)
	if current.State != run.StateCompleted {
		t.Fatalf("run %v", current)
	}
	rows := s.DB.Event.Query().Where(event.TurnIDEQ(j.turn), event.KindIn("text.delta", "progress", "step.text", "team", "team.detail", "runtime")).AllX(ctx)
	for _, e := range rows {
		if strings.Contains(e.Body, "unverified") {
			t.Fatalf("candidate leaked: %s", e.Body)
		}
	}
}

func TestRecoverTeam(t *testing.T) {
	s := testService(t)
	ctx := t.Context()
	chat, err := s.Create(ctx, "one", "recovery", false)
	if err != nil {
		t.Fatal(err)
	}
	submitTest(t, s, chat.ID, "task", "steer")
	j := nextJob(t, s, chat.ID)
	if state, err := s.begin(ctx, j); err != nil || state == nil {
		t.Fatalf("begin: %v", err)
	}
	for _, item := range []string{
		`{"id":"1","path":"/root/backend","name":"Backend","kind":"started"}`,
		`{"id":"2","path":"/root/frontend","name":"Frontend","kind":"started"}`,
		`{"id":"2","path":"/root/frontend","name":"Frontend","kind":"completed"}`,
	} {
		if err := s.emitRunning(ctx, j, "team", item); err != nil {
			t.Fatal(err)
		}
	}
	state, err := s.begin(ctx, j)
	if err != nil || state == nil {
		t.Fatalf("resume: %v", err)
	}
	history := promptJSON(state.History)
	if !strings.Contains(history, "/root/backend") || strings.Contains(history, "/root/frontend") {
		t.Fatalf("recovered agents: %s", history)
	}
	state, err = s.begin(ctx, j)
	if err != nil || state == nil || promptJSON(state.History) != history {
		t.Fatalf("recovery did not survive another restart: %v", err)
	}
	events := s.DB.Event.Query().Where(event.TurnIDEQ(j.turn), event.KindEQ("team")).Order(ent.Asc(event.FieldID)).AllX(ctx)
	if len(events) != 4 || !strings.Contains(events[3].Body, `"kind":"cancelled"`) {
		t.Fatalf("team events: %+v", events)
	}
}

func TestTaskThreadHistory(t *testing.T) {
	s := testService(t)
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	s.Model = Demo{}
	chat, err := s.Create(ctx, "one", "test", false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.SetPresentation(ctx, "one", chat.ID, Presentation{RuntimeMode: new(core.Swarm)}); err != nil {
		t.Fatal(err)
	}
	submitTest(t, s, chat.ID, "SWARM_THREAD_TEST", "steer")
	j := nextJob(t, s, chat.ID)
	if err = s.run(ctx, j); err != nil {
		t.Fatal(err)
	}
	rows := s.DB.Event.Query().Where(event.TurnIDEQ(j.turn), event.KindIn("team", "team.detail", "progress")).Order(ent.Asc(event.FieldID)).AllX(ctx)
	var id, call string
	var changed, paired bool
	var answers, summaries int
	for _, row := range rows {
		if row.Kind == "progress" {
			if strings.Contains(row.Body, "Reconcile these") {
				t.Fatal("internal feedback in parent")
			}
			continue
		}
		var e tool.TaskEvent
		if err := json.Unmarshal([]byte(row.Body), &e); err != nil {
			t.Fatal(err)
		}
		if id == "" {
			id = e.ID
		}
		if e.ID != id || e.Name != "Client" || e.Model != "demo" || e.At == 0 || e.RuntimeMode != core.Swarm {
			t.Fatalf("incorrect metadata: %+v", e)
		}
		if row.Kind == "team" {
			summaries++
			if e.Text != "" || e.Change != nil {
				t.Fatal("detail leaked into parent")
			}
			continue
		}
		if row.TaskID != id {
			t.Fatal("missing index")
		}
		switch e.Kind {
		case "answer":
			answers++
			if e.Round != int64(answers) || !strings.Contains(e.Text, "Demo reply:") {
				t.Fatalf("reply %+v", e)
			}
		case "file":
			changed = e.Round == 1 && e.Change != nil && e.Change.Added == 2 && strings.HasSuffix(e.Change.Path, "demo-client.txt") && strings.Contains(e.Change.Diff, "+ready")
		case "tool":
			if e.Round == 2 && e.Tool == "codemode" {
				call = e.CallID
			}
		case "result":
			if e.Round == 2 && e.Tool == "codemode" && call != "" && e.CallID == call {
				paired = strings.Contains(e.Text, "demo-client.txt")
			}
		}
	}
	if !changed || !paired || answers != 2 || summaries != 4 {
		t.Fatalf("change=%t tool=%t answers=%d summaries=%d", changed, paired, answers, summaries)
	}
	waits := s.DB.Event.Query().Where(event.TurnIDEQ(j.turn), event.KindIn("task.wait", "task.wait_end")).
		Order(ent.Asc(event.FieldID)).Select(event.FieldKind).StringsX(ctx)
	if len(waits) != 2 || waits[0] != "task.wait" || waits[1] != "task.wait_end" {
		t.Fatalf("missing automatic wait for the second round: %v", waits)
	}
}
