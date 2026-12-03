package agent

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"clara/internal/calendar"
	"clara/internal/db/ent"
	"clara/internal/db/ent/event"
	"clara/internal/db/ent/requestbody"
	"clara/internal/db/ent/run"
	"clara/internal/requestlog"
	"clara/pkg/model"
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
	reminder, err := s.Calendar.Create(ctx, "one", "overdue-fixture", calendar.EntryData{
		Kind: calendar.KindTask, Title: "Overdue reminder", DueDate: "2000-01-02",
	})
	if err != nil {
		t.Fatal(err)
	}
	chat := ordinaryTest(t, s)
	submitTest(t, s, chat.ID, "Check overdue reminders", "steer")
	s.Model = &capturedPromptModel{reply: func(_ context.Context, call model.Call, step int) (model.StreamResponse, error) {
		switch step {
		case 1:
			return calendarFixtureCall("subagent_task", `{"task_name":"calendar_research","role":"researcher","message":"Find overdue reminders"}`), nil
		case 2:
			for _, name := range calendarToolNames {
				if got, want := promptTool(call, name), !calendarWriteTool(name); got != want {
					t.Errorf("researcher %s advertised = %t, want %t", name, got, want)
				}
			}
			requirePromptText(t, promptLayerText(call, model.MessageRoleDeveloper), `kind="event"`, `scope="tasks"`, `kind="task"`)
			return calendarFixtureCall(calendarListToolName, `{"scope":"tasks","task_state":"overdue"}`), nil
		case 3:
			requirePromptText(t, memoryToolResult(t, call, calendarListToolName), reminder.ID, `"kind":"task"`, `"timezone":`, `"today":`)
			return residentTextStream("Reminders checked"), nil
		default:
			return residentTextStream("Checked"), nil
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
	var activityText strings.Builder
	for _, activity := range activities {
		activityText.WriteString(activity.Body)
	}
	requirePromptText(t, activityText.String(), privateNote, created.ID)
}

func TestCalendarToolRequestBodiesFollowConversationPolicy(t *testing.T) {
	for _, temporary := range []bool{false, true} {
		t.Run(fmt.Sprintf("temporary=%t", temporary), func(t *testing.T) {
			ctx := t.Context()
			s := testService(t)
			s.Calendar = calendar.New(s.DB)
			const note = "calendar-result-fixture-194"
			entry, err := s.Calendar.Create(ctx, "one", "request-log-fixture", calendar.EntryData{Kind: calendar.KindTask, Title: "Review", Notes: note})
			if err != nil {
				t.Fatal(err)
			}
			var requests atomic.Int32
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "text/event-stream")
				switch requests.Add(1) {
				case 1:
					arguments, _ := json.Marshal(calendarToolRef{ID: entry.ID})
					fmt.Fprintf(w, "data: "+`{"id":"chatcmpl_get","model":"fixture","choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"id":"call_get","type":"function","function":{"name":"calendar_get","arguments":%q}}]},"finish_reason":"tool_calls"}]}`+"\n\n", arguments)
				case 2:
					fmt.Fprint(w, "data: "+`{"id":"chatcmpl_reply","model":"fixture","choices":[{"index":0,"delta":{"content":"Read."},"finish_reason":"stop"}]}`+"\n\n")
				default:
					t.Error("unexpected model request")
				}
				fmt.Fprint(w, "data: [DONE]\n\n")
			}))
			defer upstream.Close()
			useTestModelRelay(t, s, upstream.URL, "completions")
			var chat *ent.Conversation
			if temporary {
				chat, err = s.CreateTemporaryConversation(ctx, "one", "", "")
			} else {
				chat, err = s.Create(ctx, "one", "", false)
			}
			if err != nil {
				t.Fatal(err)
			}
			submitTest(t, s, chat.ID, "Read my calendar entry", "steer")
			j := nextJob(t, s, chat.ID)
			if err := s.run(ctx, j); err != nil {
				t.Fatal(err)
			}
			state, err := s.DB.Run.Get(ctx, j.turn)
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
			requirePromptText(t, input.String(), entry.ID, note)
			requirePromptText(t, output.String(), entry.ID)
		})
	}
}

func TestCalendarMutationToolsIgnoreLegacyLocation(t *testing.T) {
	ctx := t.Context()
	s := testService(t)
	s.Calendar = calendar.New(s.DB)
	j := job{account: "one", turn: "calendar-location-fixture"}
	tools := s.calendarWriteTools(j)
	for _, item := range tools {
		info := item.Info()
		schema, err := json.Marshal(info.InputSchema)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(schema), `"location"`) || strings.Contains(info.Description, "location") {
			t.Errorf("%s advertises a location", info.Name)
		}
	}

	create := knowledgeFixtureTool(t, tools, calendarCreateToolName)
	result, err := create.Run(ctx, model.ToolCall{ID: "legacy-create", Name: calendarCreateToolName,
		Input: `{"kind":"event","title":"Event","start_date":"2030-11-24","end_date":"2030-11-25","location":"Old room"}`})
	if err != nil || result.IsError {
		t.Fatalf("create with legacy field: %+v, %v", result, err)
	}
	var receipt calendarToolMutation
	if err := json.Unmarshal([]byte(result.Content), &receipt); err != nil {
		t.Fatal(err)
	}

	update := knowledgeFixtureTool(t, tools, calendarUpdateToolName)
	input := fmt.Sprintf(`{"id":%q,"version":%d,"entry":{"kind":"event","title":"Updated event","start_date":"2030-11-24","end_date":"2030-11-25","location":"New room"}}`, receipt.ID, receipt.Version)
	result, err = update.Run(ctx, model.ToolCall{ID: "legacy-update", Name: calendarUpdateToolName, Input: input})
	if err != nil || result.IsError {
		t.Fatalf("update with legacy field: %+v, %v", result, err)
	}
	entry, err := s.Calendar.Get(ctx, j.account, receipt.ID)
	if err != nil || entry.Data.Title != "Updated event" || entry.Data.Location != "" {
		t.Fatalf("unexpected calendar entry: %+v, %v", entry, err)
	}

	get := knowledgeFixtureTool(t, s.calendarReadTools(j.account), calendarGetToolName)
	result, err = get.Run(ctx, model.ToolCall{ID: "read-entry", Name: calendarGetToolName, Input: fmt.Sprintf(`{"id":%q}`, receipt.ID)})
	if err != nil || result.IsError || strings.Contains(result.Content, `"location"`) {
		t.Fatalf("read after removing location: %+v, %v", result, err)
	}
}

func TestCalendarMutationToolsReplayLegacyLocationReceipts(t *testing.T) {
	s := testService(t)
	s.Calendar = calendar.New(s.DB)
	j := job{account: "one", turn: "calendar-location-replay"}
	tools := s.calendarWriteTools(j)
	const entryID = "retired-legacy-event"
	for _, fixture := range []struct {
		name, hash, input string
		version           int64
	}{
		{
			name:    calendarCreateToolName,
			hash:    "cfb4228bd2a3fa4476904d1c600329b8ffffc84479829e80fec108b5c8d5f277",
			input:   `{"kind":"event","title":"  Legacy event  ","notes":"Old notes","location":"  Legacy venue\t","start_date":"2026-03-08","end_date":"2026-03-09"}`,
			version: 1,
		},
		{
			name:    calendarUpdateToolName,
			hash:    "31009bc58be5cfb05fa45fc3d2628f08a86a2b5de432da8392cbcf3b0a886948",
			input:   `{"id":"retired-legacy-event","version":1,"entry":{"kind":"event","title":"Legacy newer event","notes":"Old notes","location":"  Latest venue  ","start_date":"2026-03-08","end_date":"2026-03-09"}}`,
			version: 2,
		},
	} {
		t.Run(fixture.name, func(t *testing.T) {
			ctx := t.Context()
			hash, err := hex.DecodeString(fixture.hash)
			if err != nil {
				t.Fatal(err)
			}
			if err := s.DB.CalendarOperation.Create().SetAccountID(j.account).SetOperationID(calendarMutationOperation(j.turn, fixture.name)).
				SetEntryID(entryID).SetEntryVersion(fixture.version).SetRequestHash(hash).Exec(ctx); err != nil {
				t.Fatal(err)
			}
			item := knowledgeFixtureTool(t, tools, fixture.name)
			result, err := item.Run(ctx, model.ToolCall{ID: fixture.name, Name: fixture.name, Input: fixture.input})
			if err != nil || result.IsError {
				t.Fatalf("replay with retired field: %+v, %v", result, err)
			}
			var receipt calendarToolMutation
			want := calendarToolMutation{ID: entryID, Version: fixture.version}
			if err := json.Unmarshal([]byte(result.Content), &receipt); err != nil || receipt != want {
				t.Fatalf("receipt = %+v, %v, want %+v", receipt, err, want)
			}
		})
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
