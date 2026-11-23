package agent

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"clara-cloud/ent/event"
	"clara-cloud/ent/run"
	"clara-cloud/internal/calendar"
	"clara-code/pkg/model"
)

func TestCalendarToolsByAgentRole(t *testing.T) {
	s := testService(t)
	s.Calendar = calendar.New(s.DB)
	for _, mode := range []struct {
		name string
		job  job
	}{
		{"ordinary", job{kind: "ordinary"}},
		{"personal", job{kind: "clara"}},
		{"temporary", job{kind: "ordinary", temporary: true}},
		{"plan", job{kind: "ordinary", plan: true}},
	} {
		t.Run(mode.name, func(t *testing.T) {
			tools, _ := s.assembleTools(mode.job)
			seen := make(map[string]bool)
			for _, item := range tools {
				seen[item.Info().Name] = true
			}
			for _, name := range calendarToolNames {
				want := !mode.job.inPlanMode() || !calendarWriteTool(name)
				if seen[name] != want {
					t.Errorf("%s advertised = %t, want %t", name, seen[name], want)
				}
			}
		})
	}

	ctx := t.Context()
	chat := ordinaryTest(t, s)
	submitTest(t, s, chat.ID, "\u6838\u5bf9\u65e5\u5386\u4e2d\u7684\u672a\u6392\u671f\u5f85\u529e", "steer")
	s.Model = &capturedPromptModel{reply: func(_ context.Context, call model.Call, step int) (model.StreamResponse, error) {
		switch step {
		case 1:
			return calendarFixtureCall("subagent_task", "{\"task_name\":\"calendar_research\",\"role\":\"researcher\",\"message\":\"\u6838\u5bf9\u5f85\u529e\"}"), nil
		case 2:
			for _, name := range calendarToolNames {
				if got, want := promptTool(call, name), !calendarWriteTool(name); got != want {
					t.Errorf("researcher %s advertised = %t, want %t", name, got, want)
				}
			}
			return calendarFixtureCall(calendarListToolName, `{"scope":"unscheduled"}`), nil
		case 3:
			requirePromptText(t, memoryToolResult(t, call, calendarListToolName), `"entries":[]`, `"timezone":`, `"today":`)
			return residentTextStream("\u5df2\u6838\u5bf9\u5f85\u529e"), nil
		default:
			return residentTextStream("\u5df2\u5b8c\u6210"), nil
		}
	}}
	if err := s.run(ctx, nextJob(t, s, chat.ID)); err != nil {
		t.Fatal(err)
	}
}

func TestCalendarAgentWritesAndReadsAccountEntries(t *testing.T) {
	const privateNote = "private-calendar-note-412"
	ctx := t.Context()
	s := testService(t)
	s.Calendar = calendar.New(s.DB)
	settings, err := s.Calendar.UpdateSettings(ctx, "one", 0, "Asia/Shanghai", false)
	if err != nil {
		t.Fatal(err)
	}
	chat := ordinaryTest(t, s)
	submitTest(t, s, chat.ID, "\u5b89\u6392\u65f6\u6bb5\u5e76\u91cd\u65b0\u8bfb\u53d6", "steer")
	var created calendarToolMutation
	s.Model = &capturedPromptModel{reply: func(_ context.Context, call model.Call, step int) (model.StreamResponse, error) {
		switch step {
		case 1:
			requirePromptText(t, promptLayerText(call, model.MessageRoleDeveloper), settings.Timezone, settings.Today)
			input := "{\"kind\":\"event\",\"title\":\"\u786e\u8ba4\u5b89\u6392\",\"notes\":\"" + privateNote +
				`","start_at":"2030-11-24T10:00:00+08:00","end_at":"2030-11-24T11:00:00+08:00"}`
			return calendarFixtureCall(calendarCreateToolName, input), nil
		case 2:
			output := memoryToolResult(t, call, calendarCreateToolName)
			if err := json.Unmarshal([]byte(output), &created); err != nil || created.ID == "" {
				t.Fatalf("missing calendar receipt: %s, %v", output, err)
			}
			input, err := json.Marshal(calendarToolRef{ID: created.ID})
			if err != nil {
				t.Fatal(err)
			}
			return calendarFixtureCall(calendarGetToolName, string(input)), nil
		default:
			requirePromptText(t, memoryToolResult(t, call, calendarGetToolName), privateNote, `"start_at":"2030-11-24T10:00:00+08:00"`)
			return residentTextStream("\u5df2\u5b8c\u6210"), nil
		}
	}}
	j := nextJob(t, s, chat.ID)
	if err := s.run(ctx, j); err != nil {
		t.Fatal(err)
	}
	entry, err := s.Calendar.Get(ctx, "one", created.ID)
	if err != nil || entry.Data.Notes != privateNote || entry.Version != created.Version {
		t.Fatalf("account calendar entry: %+v, %v", entry, err)
	}
	if _, err := s.Calendar.Get(ctx, "two", created.ID); !errors.Is(err, calendar.ErrNotFound) {
		t.Fatalf("cross-account read returned %v", err)
	}
	otherTool := knowledgeFixtureTool(t, s.calendarWriteTools(job{account: "two", turn: "other"}), calendarDeleteToolName)
	input, err := json.Marshal(calendarToolVersion{ID: created.ID, Version: created.Version})
	if err != nil {
		t.Fatal(err)
	}
	result, err := otherTool.Run(ctx, model.ToolCall{ID: "foreign", Name: calendarDeleteToolName, Input: string(input)})
	if err != nil || !result.IsError {
		t.Fatalf("cross-account deletion: %+v, %v", result, err)
	}
	activities, err := s.DB.Event.Query().Where(event.TurnIDEQ(j.turn), event.KindIn("tool.call", "tool.result")).All(ctx)
	if err != nil || len(activities) != 4 {
		t.Fatalf("calendar activity count = %d, %v", len(activities), err)
	}
	for _, activity := range activities {
		if strings.Contains(activity.Body, privateNote) || strings.Contains(activity.Body, created.ID) {
			t.Fatalf("calendar activity contains tool data: %s", activity.Body)
		}
	}
}

func TestCalendarToolReceiptIsRecoveredWhenStopping(t *testing.T) {
	ctx := t.Context()
	s := testService(t)
	s.Calendar = calendar.New(s.DB)
	chat := ordinaryTest(t, s)
	submitTest(t, s, chat.ID, "\u6dfb\u52a0\u5f85\u529e", "steer")
	j := nextJob(t, s, chat.ID)
	state, err := s.begin(ctx, j)
	if err != nil || state == nil {
		t.Fatalf("begin: %v", err)
	}
	call := model.ToolCall{ID: "committed", Name: calendarCreateToolName, Input: "{\"kind\":\"task\",\"title\":\"\u6536\u636e\u6062\u590d\u6d4b\u8bd5\"}"}
	state.Staged = []model.Message{{Role: model.MessageRoleAssistant, Content: []model.MessagePart{
		model.ToolCallPart{ToolCallID: call.ID, ToolName: call.Name, Input: call.Input},
		model.ToolCallPart{ToolCallID: "missing", ToolName: call.Name, Input: call.Input},
	}}}
	state.Effects = map[string]bool{call.ID: true, "missing": true}
	if err := s.save(ctx, j, state); err != nil {
		t.Fatal(err)
	}
	create := knowledgeFixtureTool(t, s.calendarWriteTools(j), call.Name)
	first, err := create.Run(ctx, call)
	if err != nil || first.IsError {
		t.Fatalf("create: %+v, %v", first, err)
	}
	retry, err := create.Run(ctx, call)
	if err != nil || retry.IsError || retry.Content != first.Content {
		t.Fatalf("retried create: %+v, %v", retry, err)
	}
	if err := s.Stop(ctx, j.account, j.conversation, false, j.turn); err != nil {
		t.Fatal(err)
	}
	stopped, err := s.DB.Run.Get(ctx, j.turn)
	if err != nil || stopped.State != run.StateStopped {
		t.Fatalf("fully resolved stop: %+v, %v", stopped, err)
	}
	saved, err := readRunCheckpoint(ctx, s.DB.Client, j.conversation, stopped.Checkpoint)
	if err != nil {
		t.Fatal(err)
	}
	_, _, results := recoveredToolExchange(t, saved.History)
	if results[call.ID] != first.Content || !strings.Contains(results["missing"], "was not committed") {
		t.Fatalf("recovered calendar results: %v", results)
	}
	page, err := s.Calendar.List(ctx, j.account, calendar.ListQuery{Scope: calendar.ScopeUnscheduled})
	if err != nil || len(page.Entries) != 1 {
		t.Fatalf("expected one calendar entry after retry and stop: %+v, %v", page, err)
	}
}

func calendarFixtureCall(name, input string) model.StreamResponse {
	return residentPartsStream(
		model.StreamPart{Type: model.StreamPartTypeToolCall, ID: name + "-fixture", ToolCallName: name, ToolCallInput: input},
		model.StreamPart{Type: model.StreamPartTypeFinish, FinishReason: model.FinishReasonToolCalls},
	)
}
