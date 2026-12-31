package reminder_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	ent "clara/ent/cloud"
	"clara/ent/cloud/event"
	"clara/ent/cloud/requestbody"
	"clara/ent/cloud/run"
	"clara/internal/selected/agent/cloud/agenttest"
	remindertools "clara/internal/selected/calendar/agent"
	"clara/internal/selected/calendar/cloud"
	"clara/internal/selected/chat/cloud/checkpoint"
	turnstate "clara/internal/selected/chat/cloud/turn"
	"clara/internal/selected/observability/cloud"
	"clara/pkg/model"
	"clara/pkg/tool/plan"
)

func TestCalendarToolsByAgentRole(t *testing.T) {
	s := agenttest.New(t)
	cal := calendar.New(s.DB)
	for _, mode := range []struct {
		name string
		job  turnstate.Job
	}{
		{"ordinary", turnstate.Job{Identity: turnstate.Identity{Kind: "ordinary"}}},
		{"personal", turnstate.Job{Identity: turnstate.Identity{Kind: "clara"}}},
		{"temporary", turnstate.Job{Identity: turnstate.Identity{Kind: "ordinary"}, Temporary: true}},
		{"plan", turnstate.Job{Identity: turnstate.Identity{Kind: "ordinary"}, Plan: true}},
	} {
		t.Run(mode.name, func(t *testing.T) {
			tools, _ := s.Tools.Assemble(mode.job)
			seen := make(map[string]model.ToolInfo)
			for _, item := range tools {
				seen[item.Info().Name] = item.Info()
			}
			for _, name := range remindertools.Names {
				info, ok := seen[name]
				if !ok {
					t.Fatalf("missing calendar tool %s", name)
				}
				if mode.job.InPlanMode() {
					denied := plan.Exploration(t.Context(), info, model.ToolCall{}) != nil
					if denied != remindertools.Writes(name) {
						t.Errorf("incorrect planning permission for %s", name)
					}
				}
			}
		})
	}

	ctx := t.Context()
	reminder, err := cal.Create(ctx, "one", "overdue-fixture", calendar.EntryData{
		Kind: calendar.KindTask, Title: "Overdue reminder", DueDate: "2000-01-02",
	})
	if err != nil {
		t.Fatal(err)
	}
	chat := agenttest.OrdinaryTest(t, s)
	agenttest.SubmitTest(t, s, chat.ID, "Check overdue reminders", "steer")
	s.Model = &agenttest.CapturedPromptModel{Reply: func(_ context.Context, call model.Call, step int) (model.StreamResponse, error) {
		switch step {
		case 1:
			return agenttest.CalendarFixtureCall("clara__subagent__spawn", `{"wait":true,"name":"calendar_research","role":"researcher","task":"Find overdue reminders"}`), nil
		case 2:
			for _, name := range remindertools.Names {
				if got, want := agenttest.PromptTool(call, name), !remindertools.Writes(name); got != want {
					t.Errorf("researcher %s advertised = %t, want %t", name, got, want)
				}
			}
			guidance := agenttest.PromptLayerText(call, model.MessageRoleDeveloper)
			agenttest.RequirePromptText(t, guidance, `scope="tasks"`, `kind="task"`)
			if strings.Contains(guidance, remindertools.Make) {
				t.Error("researcher received calendar write instructions")
			}
			return agenttest.CalendarFixtureCall(remindertools.List, `{"scope":"tasks","task_state":"overdue"}`), nil
		case 3:
			agenttest.RequirePromptText(t, agenttest.MemoryToolResult(t, call, remindertools.List), reminder.ID, `"kind":"task"`, `"timezone":`, `"today":`)
			return agenttest.ResidentTextStream("Reminders checked"), nil
		default:
			return agenttest.ResidentTextStream("Checked"), nil
		}
	}}
	if err := s.Execution.Run(ctx, agenttest.NextJob(t, s, chat.ID)); err != nil {
		t.Fatal(err)
	}
}

func TestCalendarAgentWritesAndReadsAccountEntries(t *testing.T) {
	const privateNote = "private-calendar-note-412"
	ctx := t.Context()
	s := agenttest.New(t)
	cal := calendar.New(s.DB)
	settings, err := cal.UpdateSettings(ctx, "one", 0, "Asia/Shanghai", false)
	if err != nil {
		t.Fatal(err)
	}
	chat := agenttest.OrdinaryTest(t, s)
	agenttest.SubmitTest(t, s, chat.ID, "\u5b89\u6392\u65f6\u6bb5\u5e76\u91cd\u65b0\u8bfb\u53d6", "steer")
	var created remindertools.Mutation
	s.Model = &agenttest.CapturedPromptModel{Reply: func(_ context.Context, call model.Call, step int) (model.StreamResponse, error) {
		switch step {
		case 1:
			agenttest.RequirePromptText(t, agenttest.PromptLayerText(call, model.MessageRoleUser), settings.Timezone, settings.Today)
			input := "{\"kind\":\"task\",\"title\":\"\u786e\u8ba4\u5b89\u6392\",\"notes\":\"" + privateNote +
				`","due_at":"2030-11-24T10:00:00+08:00"}`
			return agenttest.CalendarFixtureCall(remindertools.Make, input), nil
		case 2:
			output := agenttest.MemoryToolResult(t, call, remindertools.Make)
			if err := json.Unmarshal([]byte(output), &created); err != nil || created.ID == "" {
				t.Fatalf("missing calendar receipt: %s, %v", output, err)
			}
			input, err := json.Marshal(remindertools.Ref{ID: created.ID})
			if err != nil {
				t.Fatal(err)
			}
			return agenttest.CalendarFixtureCall(remindertools.Read, string(input)), nil
		default:
			agenttest.RequirePromptText(t, agenttest.MemoryToolResult(t, call, remindertools.Read), privateNote, `"due_at":"2030-11-24T10:00:00+08:00"`)
			return agenttest.ResidentTextStream("\u5df2\u5b8c\u6210"), nil
		}
	}}
	j := agenttest.NextJob(t, s, chat.ID)
	if err := s.Execution.Run(ctx, j); err != nil {
		t.Fatal(err)
	}
	entry, err := cal.Get(ctx, "one", created.ID)
	if err != nil || entry.Data.Notes != privateNote || entry.Version != created.Version {
		t.Fatalf("account calendar entry: %+v, %v", entry, err)
	}
	if _, err := cal.Get(ctx, "two", created.ID); !errors.Is(err, calendar.ErrNotFound) {
		t.Fatalf("cross-account read returned %v", err)
	}
	otherTool := agenttest.KnowledgeFixtureTool(t, s.Tools.Extra.Write(turnstate.Job{Identity: turnstate.Identity{Account: "two", Turn: "other"}}), remindertools.Remove)
	input, err := json.Marshal(remindertools.Version(created))
	if err != nil {
		t.Fatal(err)
	}
	result, err := otherTool.Run(ctx, model.ToolCall{ID: "foreign", Name: remindertools.Remove, Input: string(input)})
	if err != nil || !result.IsError {
		t.Fatalf("cross-account deletion: %+v, %v", result, err)
	}
	activities, err := s.DB.Event.Query().Where(event.TurnIDEQ(j.Turn), event.KindIn("tool.call", "tool.result")).All(ctx)
	if err != nil || len(activities) != 8 {
		t.Fatalf("calendar activity count = %d, %v", len(activities), err)
	}
	var activityText strings.Builder
	for _, activity := range activities {
		activityText.WriteString(activity.Body)
	}
	agenttest.RequirePromptText(t, activityText.String(), privateNote, created.ID)
}

func TestCalendarToolRequestBodiesFollowConversationPolicy(t *testing.T) {
	for _, temporary := range []bool{false, true} {
		t.Run(fmt.Sprintf("temporary=%t", temporary), func(t *testing.T) {
			ctx := t.Context()
			s := agenttest.New(t)
			cal := calendar.New(s.DB)
			const note = "calendar-result-fixture-194"
			entry, err := cal.Create(ctx, "one", "request-log-fixture", calendar.EntryData{Kind: calendar.KindTask, Title: "Review", Notes: note})
			if err != nil {
				t.Fatal(err)
			}
			var requests atomic.Int32
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "text/event-stream")
				switch requests.Add(1) {
				case 1:
					args, _ := json.Marshal(remindertools.Ref{ID: entry.ID})
					arguments, _ := json.Marshal(map[string]string{"code": "return await tools.clara__reminder__read(" + string(args) + ")"})
					fmt.Fprintf(w, "data: "+`{"id":"chatcmpl_get","model":"fixture","choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"id":"call_get","type":"function","function":{"name":"codemode","arguments":%q}}]},"finish_reason":"tool_calls"}]}`+"\n\n", arguments)
				case 2:
					fmt.Fprint(w, "data: "+`{"id":"chatcmpl_reply","model":"fixture","choices":[{"index":0,"delta":{"content":"Read."},"finish_reason":"stop"}]}`+"\n\n")
				default:
					t.Error("unexpected model request")
				}
				fmt.Fprint(w, "data: [DONE]\n\n")
			}))
			defer upstream.Close()
			agenttest.UseTestModelRelay(t, s, upstream.URL, "completions")
			var chat *ent.Conversation
			if temporary {
				chat, err = s.Conversations.CreateTemporaryConversation(ctx, "one", "", "")
			} else {
				chat, err = s.Conversations.Create(ctx, "one", "", false)
			}
			if err != nil {
				t.Fatal(err)
			}
			agenttest.SubmitTest(t, s, chat.ID, "Read my calendar entry", "steer")
			j := agenttest.NextJob(t, s, chat.ID)
			if err := s.Execution.Run(ctx, j); err != nil {
				t.Fatal(err)
			}
			state, err := s.DB.Run.Get(ctx, j.Turn)
			if err != nil || state.State != run.StateCompleted || requests.Load() != 2 {
				t.Fatalf("expected completed two-step run: %v, %v", state, err)
			}
			bodies, err := s.DB.RequestBody.Query().All(ctx)
			if err != nil {
				t.Fatal(err)
			}
			if temporary {
				if len(bodies) != 2*int(requests.Load()) {
					t.Fatalf("expected an omitted status for both body directions, got %d records", len(bodies))
				}
				for _, body := range bodies {
					if body.State != requestlog.StateOmitted || body.Format != "" || len(body.Body) != 0 {
						t.Fatalf("temporary request recorded a %s body with state %s and %d bytes", body.Direction, body.State, len(body.Body))
					}
				}
				return
			}
			var input, output strings.Builder
			for _, body := range bodies {
				if body.Direction == requestbody.DirectionInput {
					input.Write(body.Body)
				} else {
					output.Write(body.Body)
				}
			}
			agenttest.RequirePromptText(t, input.String(), entry.ID, note)
			agenttest.RequirePromptText(t, output.String(), entry.ID)
		})
	}
}

func TestCalendarToolReceiptIsRecoveredWhenStopping(t *testing.T) {
	ctx := t.Context()
	s := agenttest.New(t)
	cal := calendar.New(s.DB)
	chat := agenttest.OrdinaryTest(t, s)
	agenttest.SubmitTest(t, s, chat.ID, "\u6dfb\u52a0\u5f85\u529e", "steer")
	j := agenttest.NextJob(t, s, chat.ID)
	state, err := s.Execution.Begin(ctx, j)
	if err != nil || state == nil {
		t.Fatalf("begin: %v", err)
	}
	call := model.ToolCall{ID: "committed", Name: remindertools.Make, Input: "{\"kind\":\"task\",\"title\":\"\u6536\u636e\u6062\u590d\u6d4b\u8bd5\"}"}
	state.Staged = []model.Message{{Role: model.MessageRoleAssistant, Content: []model.MessagePart{
		model.ToolCallPart{ToolCallID: call.ID, ToolName: call.Name, Input: call.Input},
		model.ToolCallPart{ToolCallID: "missing", ToolName: call.Name, Input: call.Input},
	}}}
	state.Effects = map[string]bool{call.ID: true, "missing": true}
	if err := s.Checkpoint.Save(ctx, j, state); err != nil {
		t.Fatal(err)
	}
	create := agenttest.KnowledgeFixtureTool(t, s.Tools.Extra.Write(j), call.Name)
	first, err := create.Run(ctx, call)
	if err != nil || first.IsError {
		t.Fatalf("create: %+v, %v", first, err)
	}
	retry, err := create.Run(ctx, call)
	if err != nil || retry.IsError || retry.Content != first.Content {
		t.Fatalf("retried create: %+v, %v", retry, err)
	}
	if err := s.Conversations.Stop(ctx, j.Account, j.Conversation, false, j.Turn); err != nil {
		t.Fatal(err)
	}
	stopped, err := s.DB.Run.Get(ctx, j.Turn)
	if err != nil || stopped.State != run.StateStopped {
		t.Fatalf("fully resolved stop: %+v, %v", stopped, err)
	}
	saved, err := checkpoint.ReadRunCheckpoint(ctx, s.DB.Client, j.Conversation, stopped.Checkpoint)
	if err != nil {
		t.Fatal(err)
	}
	_, _, results := agenttest.RecoveredToolExchange(t, saved.History)
	if results[call.ID] != first.Content || !strings.Contains(results["missing"], "was not committed") {
		t.Fatalf("recovered calendar results: %v", results)
	}
	page, err := cal.List(ctx, j.Account, calendar.ListQuery{Scope: calendar.ScopeUnscheduled})
	if err != nil || len(page.Entries) != 1 {
		t.Fatalf("expected one calendar entry after retry and stop: %+v, %v", page, err)
	}
}
