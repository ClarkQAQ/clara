package reminder_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"

	"clara/internal/selected/agent/cloud/agenttest"
	"clara/internal/selected/calendar/cloud"
	"clara/internal/selected/chat/cloud/checkpoint"
	turnstate "clara/internal/selected/chat/cloud/turn"
	"clara/pkg/codemode"
	"clara/pkg/core"
	"clara/pkg/model"
)

func TestReminderScriptRecoveryWithReusedProviderID(t *testing.T) {
	s := agenttest.New(t)
	ctx := t.Context()
	cal := calendar.New(s.DB)
	j := turnstate.Job{Identity: turnstate.Identity{Account: "one", Turn: "same-turn"}}
	language := &agenttest.CapturedPromptModel{Reply: func(_ context.Context, _ model.Call, step int) (model.StreamResponse, error) {
		if step <= 2 {
			return agenttest.CalendarFixtureCall("codemode", fmt.Sprintf(`{"code":"return await tools.clara.reminder.make({kind:'task',title:'Task %d'})"}`, step)), nil
		}
		return agenttest.ResidentTextStream("Done."), nil
	}}
	engine := core.NewAgent(language, core.WithTools(s.Tools.Extra.Write(j)...))
	var pending []json.RawMessage
	mode := &core.CodeMode{Save: func(_ context.Context, data json.RawMessage) error {
		var script struct {
			Journal  codemode.Journal
			Receipts map[string]core.ScriptReceipt
		}
		if err := json.Unmarshal(data, &script); err != nil {
			return err
		}
		if len(script.Receipts) == 0 && len(script.Journal.Calls) == 1 && script.Journal.Calls[0].Status == "running" {
			pending = append(pending, data)
		}
		return nil
	}}
	if _, err := engine.Stream(ctx, core.AgentStreamCall{Prompt: "Create reminders", CodeMode: mode}); err != nil {
		t.Fatal(err)
	}
	page, err := cal.List(ctx, j.Account, calendar.ListQuery{Scope: calendar.ScopeUnscheduled})
	if err != nil || len(pending) != 2 || len(page.Entries) != 2 {
		t.Fatalf("pending=%d entries=%+v error=%v", len(pending), page.Entries, err)
	}
	for i, raw := range pending {
		state := &checkpoint.State{Script: raw, Effects: map[string]bool{"codemode-fixture/c1": true}}
		if err := s.Tools.Extra.RecoverEffects(ctx, s.DB.Client, j, state); err != nil || state.RecoverPending() {
			t.Fatalf("committed reminder left uncertain: %v", err)
		}
		var output string
		_, err := core.NewAgent(language).Stream(ctx, core.AgentStreamCall{
			Prompt:   "Resume",
			CodeMode: &core.CodeMode{Pending: raw, Recover: s.Tools.RecoverScriptTool(j)},
			OnToolResult: func(r core.ToolResultContent) error {
				if text, ok := model.AsToolResultOutputType[model.ToolResultOutputContentText](r.Result); ok {
					output = text.Text
				}
				return nil
			},
		})
		for _, entry := range page.Entries {
			if entry.Data.Title == fmt.Sprintf("Task %d", i+1) && (err != nil || !strings.Contains(output, entry.ID)) {
				t.Fatalf("expected %q in recovered output %q: %v", entry.ID, output, err)
			}
		}
	}
}

func TestRecoveryKeepsUnconfirmedCommandsUncertain(t *testing.T) {
	s := agenttest.New(t)
	j := turnstate.Job{Identity: turnstate.Identity{Account: "one", Turn: "resume"}}
	recoverCall := s.Tools.RecoverScriptTool(j)
	call := model.ToolCall{Name: "clara__reminder__make", ID: "missing"}
	if _, err := recoverCall(t.Context(), call); !errors.Is(err, codemode.ErrUncertain) {
		t.Fatalf("disabled reminder: %v", err)
	}

	for _, name := range []string{"clara__reminder__make", "clara__reminder__list", "mcp__example__write", "clara__subagent__send"} {
		call.Name = name
		if _, err := recoverCall(t.Context(), call); !errors.Is(err, codemode.ErrUncertain) {
			t.Errorf("unconfirmed %s: %v", name, err)
		}
	}
}
