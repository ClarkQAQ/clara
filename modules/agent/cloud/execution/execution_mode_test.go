package execution_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	ent "clara/ent/cloud"
	"clara/ent/cloud/event"
	"clara/ent/cloud/run"
	"clara/internal/selected/agent/cloud/agenttest"
	"clara/internal/selected/agent/cloud/demo"
	chats "clara/internal/selected/chat/cloud"
	"clara/internal/selected/chat/cloud/host"
	"clara/pkg/core"
	"clara/pkg/model"
	"clara/pkg/tool/subagent"
)

func TestTurnRuntimeSnapshot(t *testing.T) {
	s := agenttest.New(t)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	s.Model = demo.Fixture{}
	chat, err := s.Conversations.Create(ctx, "one", "team", false)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Blobs.Write(ctx, "one", "/team-notes.txt", []byte("notes"), 0600, false, false); err != nil {
		t.Fatal(err)
	}
	set := func(mode string) {
		if _, err := s.Conversations.SetPresentation(ctx, "one", chat.ID, chats.Presentation{RuntimeMode: &mode}); err != nil {
			t.Fatal(err)
		}
	}
	set(core.Swarm)
	agenttest.SubmitTest(t, s, chat.ID, "SWARM_TEAM_TEST", "steer")
	set(core.Persistent)
	if _, err := s.Conversations.Submit(ctx, "one", chat.ID, chats.SubmitInput{Text: "SWARM_TEAM_TEST", Mode: "queue", RequestID: "persistent-team"}); err != nil {
		t.Fatal(err)
	}
	set(core.Swarm)
	if _, err := s.Conversations.Submit(ctx, "one", chat.ID, chats.SubmitInput{Text: "SWARM_TEAM_TEST", Mode: "queue", RequestID: "second-swarm-team"}); err != nil {
		t.Fatal(err)
	}
	set("")
	for _, mode := range []string{core.Swarm, core.Persistent, core.Swarm} {
		if err := s.Conversations.PromoteQueues(ctx); err != nil {
			t.Fatal(err)
		}
		j := agenttest.NextJob(t, s, chat.ID)
		if j.RuntimeMode != mode {
			t.Fatalf("job mode %q, want %q", j.RuntimeMode, mode)
		}
		if err := s.Execution.Run(ctx, j); err != nil {
			t.Fatal(err)
		}
		current, err := s.DB.Run.Get(ctx, j.Turn)
		if err != nil || current.State != run.StateCompleted {
			t.Fatalf("run %+v: %v", current, err)
		}
		events, err := s.DB.Event.Query().Where(event.TurnIDEQ(j.Turn), event.KindEQ("team.detail")).Order(ent.Asc(event.FieldID)).All(ctx)
		if err != nil {
			t.Fatal(err)
		}
		workers := 0
		sent, output, reported, verified := false, false, false, false
		for _, row := range events {
			var e subagent.Event
			if err := json.Unmarshal([]byte(row.Body), &e); err != nil {
				t.Fatal(err)
			}
			if e.Role == "verifier" {
				if mode != core.Persistent || workers != 3 {
					t.Fatalf("%s started verification after %d workers", mode, workers)
				}
				if e.Kind == "tool" && e.Tool == "codemode" && strings.Contains(e.Text, "tools.clara__verification__report(") {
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
	s := agenttest.New(t)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	chat, err := s.Conversations.Create(ctx, "one", "test", false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.Conversations.SetPresentation(ctx, "one", chat.ID, chats.Presentation{RuntimeMode: new(core.Persistent)}); err != nil {
		t.Fatal(err)
	}
	agenttest.SubmitTest(t, s, chat.ID, "goal", "steer")
	j := agenttest.NextJob(t, s, chat.ID)
	s.Model = &agenttest.CapturedPromptModel{Reply: func(_ context.Context, call model.Call, step int) (model.StreamResponse, error) {
		policy := agenttest.PromptLayerText(call, model.MessageRoleDeveloper)
		effort := call.ProviderOptions.ReasoningEffort
		if step == 2 || step == 5 {
			if effort != nil {
				t.Errorf("verifier request %d overrode default effort with %q", step, *effort)
			}
			agenttest.CheckDirectTools(t, call, "codemode", "read", "shell")
			if !agenttest.PromptTool(call, "clara__verification__report") || agenttest.PromptTool(call, "handoff") {
				t.Error("verifier needs a script-only verdict tool and no handoff")
			}
			agenttest.RequirePromptText(t, policy, "Independently verify", "<codemode>", "clara__source__list")
			agenttest.RequirePromptText(t, agenttest.PromptLayerText(call, model.MessageRoleUser), "tools.clara__verification__report(")
			if strings.Contains(policy, "Active workflows:") {
				t.Error("verifier inherited the parent workflows")
			}
		} else {
			if effort == nil || *effort != "high" {
				t.Errorf("main request %d did not use maximum effort: %v", step, effort)
			}
			agenttest.RequirePromptText(t, policy, "Active workflows: swarm, persistent")
			if agenttest.PromptTool(call, "clara__verification__report") {
				t.Error("parent received the verifier's verdict tool")
			}
		}
		switch step {
		case 1:
			return agenttest.ResidentTextStream("unverified answer"), nil
		case 2:
			input, _ := json.Marshal(map[string]string{"code": `const schema = JSON.stringify(await api("clara__verification__report"))
if (!schema.includes("delay_ms") || !schema.includes("evidence")) throw new Error("missing verdict contract")
return await tools.clara__verification__report({status:"needs_work", evidence:"test the edge case"})`})
			return agenttest.WebFixtureCall("codemode", string(input)), nil
		case 3:
			if !strings.Contains(host.PromptJSON(call.Prompt), "test the edge case") {
				t.Error("feedback missing")
			}
			return agenttest.ResidentPartsStream(agenttest.FixtureToolCall("wait", "clara__runtime__sleep", `{"duration_ms":50000,"reason":"test"}`), model.StreamPart{Type: model.StreamPartTypeFinish, FinishReason: model.FinishReasonToolCalls}), nil
		case 4:
			return agenttest.ResidentTextStream("verified answer"), nil
		case 5:
			return agenttest.WebFixtureCall("clara__verification__report", `{"status":"passed","evidence":"verified"}`), nil
		default:
			return nil, context.Canceled
		}
	}}
	if err := s.Execution.Run(ctx, j); err != nil {
		t.Fatal(err)
	}
	current, err := s.DB.Run.Get(ctx, j.Turn)
	if err != nil || current.WakeAt <= host.Now() || current.State != run.StateRunning {
		t.Fatalf("expected suspended run %v: %v", current, err)
	}
	agenttest.SubmitTest(t, s, chat.ID, "wake up", "steer")
	if current = s.DB.Run.GetX(ctx, j.Turn); current.WakeAt != 0 {
		t.Fatal("steering did not wake run")
	}
	if err := s.Execution.Run(ctx, j); err != nil {
		t.Fatal(err)
	}
	current = s.DB.Run.GetX(ctx, j.Turn)
	if current.State != run.StateCompleted {
		t.Fatalf("run %v", current)
	}
	rows := s.DB.Event.Query().Where(event.TurnIDEQ(j.Turn), event.KindIn("text.delta", "progress", "step.text", "team", "team.detail", "runtime")).AllX(ctx)
	for _, e := range rows {
		if strings.Contains(e.Body, "unverified") {
			t.Fatalf("candidate leaked: %s", e.Body)
		}
	}
}

func TestRecoverTeam(t *testing.T) {
	s := agenttest.New(t)
	ctx := t.Context()
	chat, err := s.Conversations.Create(ctx, "one", "recovery", false)
	if err != nil {
		t.Fatal(err)
	}
	agenttest.SubmitTest(t, s, chat.ID, "task", "steer")
	j := agenttest.NextJob(t, s, chat.ID)
	if state, err := s.Execution.Begin(ctx, j); err != nil || state == nil {
		t.Fatalf("begin: %v", err)
	}
	for _, item := range []string{
		`{"id":"1","path":"/root/backend","name":"Backend","kind":"started"}`,
		`{"id":"2","path":"/root/frontend","name":"Frontend","kind":"started"}`,
		`{"id":"2","path":"/root/frontend","name":"Frontend","kind":"completed"}`,
	} {
		if err := s.Events.EmitRunning(ctx, j, "team", item); err != nil {
			t.Fatal(err)
		}
	}
	state, err := s.Execution.Begin(ctx, j)
	if err != nil || state == nil {
		t.Fatalf("resume: %v", err)
	}
	history := host.PromptJSON(state.History)
	if !strings.Contains(history, "/root/backend") || strings.Contains(history, "/root/frontend") {
		t.Fatalf("recovered agents: %s", history)
	}
	state, err = s.Execution.Begin(ctx, j)
	if err != nil || state == nil || host.PromptJSON(state.History) != history {
		t.Fatalf("recovery did not survive another restart: %v", err)
	}
	events := s.DB.Event.Query().Where(event.TurnIDEQ(j.Turn), event.KindEQ("team")).Order(ent.Asc(event.FieldID)).AllX(ctx)
	if len(events) != 4 || !strings.Contains(events[3].Body, `"kind":"cancelled"`) {
		t.Fatalf("team events: %+v", events)
	}
}

func TestTaskThreadHistory(t *testing.T) {
	s := agenttest.New(t)
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	s.Model = demo.Fixture{}
	chat, err := s.Conversations.Create(ctx, "one", "test", false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.Conversations.SetPresentation(ctx, "one", chat.ID, chats.Presentation{RuntimeMode: new(core.Swarm)}); err != nil {
		t.Fatal(err)
	}
	agenttest.SubmitTest(t, s, chat.ID, "SWARM_THREAD_TEST", "steer")
	j := agenttest.NextJob(t, s, chat.ID)
	if err = s.Execution.Run(ctx, j); err != nil {
		t.Fatal(err)
	}
	rows := s.DB.Event.Query().Where(event.TurnIDEQ(j.Turn), event.KindIn("team", "team.detail", "progress")).Order(ent.Asc(event.FieldID)).AllX(ctx)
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
		var e subagent.Event
		if err := json.Unmarshal([]byte(row.Body), &e); err != nil {
			t.Fatal(err)
		}
		if e.Kind == "subagent.receipt" {
			if e.ScriptID == "" {
				t.Fatal("missing script receipt id")
			}
			continue
		}
		if id == "" {
			id = e.ID
		}
		if e.ID != id || e.Name != "client" || e.Model != "demo" || e.At == 0 || e.RuntimeMode != core.Swarm {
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
	waits := s.DB.Event.Query().Where(event.TurnIDEQ(j.Turn), event.KindIn("task.wait", "task.wait_end")).
		Order(ent.Asc(event.FieldID)).Select(event.FieldKind).StringsX(ctx)
	if len(waits) != 2 || waits[0] != "task.wait" || waits[1] != "task.wait_end" {
		t.Fatalf("missing automatic wait for the second round: %v", waits)
	}
}
