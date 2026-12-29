package subagent

import (
	"context"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"clara/pkg/core"
	"clara/pkg/model"
	"clara/pkg/tool"
	plantool "clara/pkg/tool/plan"
	sdk "github.com/coder/acp-go-sdk"
)

type acpPromptEcho struct{ model.LanguageModel }

func (acpPromptEcho) Stream(_ context.Context, call model.Call) (model.StreamResponse, error) {
	var prompts []string
	for _, message := range call.Prompt {
		if message.Role == model.MessageRoleUser {
			text, _ := model.AsMessagePart[model.TextPart](message.Content[0])
			prompts = append(prompts, text.Text)
		}
	}
	return slices.Values([]model.StreamPart{
		{Type: model.StreamPartTypeTextStart, ID: "reply"},
		{Type: model.StreamPartTypeTextDelta, ID: "reply", Delta: strings.Join(prompts, "|")},
		{Type: model.StreamPartTypeTextEnd, ID: "reply"},
		{Type: model.StreamPartTypeFinish, FinishReason: model.FinishReasonStop},
	}), nil
}

func TestACPTaskAnnouncesOnlyPlanModeChanges(t *testing.T) {
	const fixture = "CLARA_TEST_ACP_PROMPT_ECHO"
	if os.Getenv(fixture) == "1" {
		server, err := core.NewACPServer(core.ACPServerConfig{
			Open: func(ctx context.Context, _, _ string, _ []sdk.McpServer) (core.ACPBinding, error) {
				session, err := core.NewSession(ctx, core.NewAgent(acpPromptEcho{}), nil)
				return core.ACPBinding{Session: session}, err
			},
			Resume: func(ctx context.Context, req sdk.ResumeSessionRequest) (core.ACPBinding, sdk.ResumeSessionResponse, error) {
				store := core.NewMemoryStore()
				id := string(req.SessionId)
				if err := store.Save(ctx, core.State{ID: id, Revision: 1}); err != nil {
					return core.ACPBinding{}, sdk.ResumeSessionResponse{}, err
				}
				session, err := core.OpenSession(ctx, core.NewAgent(acpPromptEcho{}), store, id)
				return core.ACPBinding{Session: session}, sdk.ResumeSessionResponse{}, err
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		if err := server.Serve(t.Context(), os.Stdin, os.Stdout); err != nil {
			t.Fatal(err)
		}
		return
	}
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	backend := NewACPBackend(map[string]core.ACPExternalConfig{
		"remote": {
			Command: os.Args[0], Args: []string{"-test.run=^TestACPTaskAnnouncesOnlyPlanModeChanges$"},
			Env: map[string]string{fixture: "1"}, Cwd: t.TempDir(),
		},
	}, 1)
	var events []Event
	backend.Event = func(_ context.Context, e Event) error { events = append(events, e); return nil }
	for _, scenario := range []struct {
		plan   bool
		resume string
	}{{false, ""}, {true, ""}, {false, "existing"}} {
		events = nil
		task, err := backend.Spawn(plantool.WithMode(ctx, scenario.plan), Spec{
			Name: "remote", Role: "remote", Message: "Start.", ResumeSessionID: scenario.resume,
		})
		if err != nil {
			t.Fatal(err)
		}
		for _, input := range []struct {
			planning bool
			text     string
		}{{true, "Inspect."}, {true, "Check."}, {false, "Execute."}, {false, "Verify."}} {
			if err := backend.Send(plantool.WithMode(ctx, input.planning), task.ID, input.text, true); err != nil {
				_ = backend.CloseTask(ctx, task.ID)
				t.Fatal(err)
			}
		}
		got, err := backend.Wait(ctx, task.ID, 10*time.Second)
		if closeErr := backend.CloseTask(ctx, task.ID); closeErr != nil {
			t.Fatal(closeErr)
		}
		if err != nil || got.Status != "completed" {
			t.Fatalf("wait: %+v, %v", got, err)
		}
		if len(events) < 10 || events[0].Kind != "started" || events[0].Text != "Start." || events[len(events)-1].Round != 5 || events[len(events)-1].Text != got.Result {
			t.Fatalf("external task history: %+v", events)
		}
		inputs := strings.Split(got.Result, "|")
		enter := 0
		if !scenario.plan {
			enter = 1
		}
		if len(inputs) != 5 || !strings.Contains(inputs[enter], "Current mode: plan") || !strings.Contains(inputs[enter], "SSH") ||
			!strings.Contains(inputs[3], "Current mode: execute") || strings.Contains(got.Result, "<proposed_plan>") {
			t.Fatalf("missing mode change in %q", inputs)
		}
		announced := []int{enter, 3}
		if !scenario.plan {
			if !strings.Contains(inputs[0], "Current mode: execute") {
				t.Fatalf("missing initial mode in %q", inputs[0])
			}
			announced = append(announced, 0)
		}
		for _, i := range announced {
			_, inputs[i], _ = strings.Cut(inputs[i], "</collaboration_mode>\n\n")
		}
		if !slices.Equal(inputs, []string{"Start.", "Inspect.", "Check.", "Execute.", "Verify."}) {
			t.Fatalf("scenario %+v, inputs %q", scenario, inputs)
		}
	}
}

func TestACPSubagentArchiveAndRestore(t *testing.T) {
	scope, _ := subagentFixture(t, nil, nil)
	dir := t.TempDir()
	backend := NewACPBackend(map[string]core.ACPExternalConfig{
		"remote": {
			Command: os.Args[0], Args: []string{"-test.run=^TestACPTaskAnnouncesOnlyPlanModeChanges$"},
			Env: map[string]string{"CLARA_TEST_ACP_PROMPT_ECHO": "1"}, Cwd: dir,
		},
	}, 1)
	t.Cleanup(func() {
		if backend.lookup("worker") != nil {
			_ = backend.CloseTask(context.Background(), "worker")
		}
	})
	tools := map[string]tool.Tool{}
	for _, item := range ToolsWithACP(scope, backend, backend) {
		tools[strings.TrimPrefix(item.Info().Name, subagentPrefix)] = item
	}
	call := func(action, input string) string {
		t.Helper()
		return runSubagent(t, tools[action], action, input)
	}
	if got := call("spawn", `{"role":"remote","name":"worker","resume_session_id":"prior","once":true,"task":"first"}`); !strings.Contains(got, "first") {
		t.Fatal(got)
	}
	for _, next := range []string{"second", "third"} {
		if got := call("list", "{}"); strings.Contains(got, "worker") {
			t.Fatal(got)
		}
		if got := call("list", `{"archived":true}`); !strings.Contains(got, `"archived":true`) || !strings.Contains(got, dir) {
			t.Fatal(got)
		}
		if got := call("send", `{"to":"worker","wait":true,"message":"`+next+`"}`); !strings.Contains(got, "first") || !strings.Contains(got, next) {
			t.Fatal(got)
		}
		if got := call("config", `{"name":"worker"}`); !strings.Contains(got, `"archived":false`) {
			t.Fatal(got)
		}
		call("stop", `{"name":"worker","archive":true}`)
	}
	call("close", `{"target":"worker"}`)
	if got := call("list", `{"archived":true}`); strings.Contains(got, "worker") {
		t.Fatal(got)
	}
}
