package coding

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	session "clara/internal/selected/coding/code/store"
	"clara/internal/selected/settings/code"
	"clara/pkg/appwire"
	"clara/pkg/core"
	"clara/pkg/core/prompt"
	modelapi "clara/pkg/model"
	toolapi "clara/pkg/tool"
	filestool "clara/pkg/tool/files"
	"clara/pkg/tool/shell"
	"clara/pkg/tool/subagent"
	"clara/pkg/util/errs"
)

func TestACPConfigurationResources(t *testing.T) {
	cfg := setting.Config{Theme: "dark", Resources: map[string]map[string]string{"prompts": {"build": "/project/.clara/prompts/build.md"}}}
	got := optionsView(cfg, appwire.Selection{}, false)
	if got.Theme != "dark" || got.Resources["prompts"]["build"] != "/project/.clara/prompts/build.md" {
		t.Fatal(got)
	}
}

func TestACPDiscoveryToolScope(t *testing.T) {
	c, host := testHost(t, t.TempDir(), DemoModel{})
	hasDiscovery := func(items []modelapi.AgentTool) bool {
		return slices.ContainsFunc(items, func(item modelapi.AgentTool) bool {
			return item.Info().Name == "clara__subagent__list" && strings.Contains(item.Info().Description, "external ACP")
		})
	}
	if hasDiscovery(c.items) {
		t.Fatal("ACP discovery requires an external role")
	}
	host.Config.ACP = map[string]setting.ACP{"helper": {Command: "unused-fixture", ConnectTimeoutSec: 1800}}
	host.Config.Timeouts.SessionWriteSeconds = 25
	store := session.New(host.Config.Home, session.Meta{Project: c.Workspace.Root, Cwd: c.Workspace.Cwd})
	withACP, err := host.Open(t.Context(), c.Workspace, store, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer withACP.Close()
	if agent := withACP.external.Agents["helper"]; agent.ConnectTimeout != 30*time.Minute || agent.CloseTimeout != 25*time.Second {
		t.Fatalf("ACP deadlines: %+v", agent)
	}
	for _, mode := range []prompt.Mode{prompt.Execute, prompt.Plan} {
		call := withACP.Call(mode)
		_, prepared, err := call.PrepareStep(t.Context(), core.PrepareStepFunctionOptions{})
		if err != nil || !hasDiscovery(prepared.Tools) {
			t.Fatalf("ACP discovery unavailable in %s: %v", mode, err)
		}
		for _, item := range prepared.Tools {
			name := item.Info().Name
			if name == "clara__subagent__list" || name == "clara__subagent__spawn" {
				configured := item.(configuredTool)
				if timeout := configured.CallTimeout(modelapi.ToolCall{Input: `{"role":"helper"}`}); timeout != 30*time.Minute {
					t.Fatalf("%s shortens external initialization to %v", name, timeout)
				}
				if timeout := configured.CallTimeout(modelapi.ToolCall{Input: `{"role":"general"}`}); timeout != 0 {
					t.Fatalf("external timeout applied to local %s: %v", name, timeout)
				}
			}
		}
		for _, marker := range []string{"helper", "tools.clara__subagent__list", "resume_session_id", "tools.clara__subagent__spawn"} {
			if !strings.Contains(contextText(prepared.Messages), marker) {
				t.Errorf("missing %s in %s ACP policy", marker, mode)
			}
		}
	}
	_, err = withACP.backend.Spawn(t.Context(), subagent.Spec{
		Role: "general", Name: "local", Message: "continue", ResumeSessionID: "remote-id",
	})
	if !errs.IsCode(err, errs.CodeInvalidArgument) {
		t.Fatalf("local role accepted a remote session ID: %v", err)
	}
}

func testHost(t *testing.T, cwd string, model modelapi.LanguageModel) (*Conversation, Host) {
	t.Helper()
	workspace, err := ResolveWorkspace(cwd)
	if err != nil {
		t.Fatal(err)
	}
	host := Host{Config: setting.Config{Home: t.TempDir(), DefaultModel: "fixture",
		Models: map[string]setting.Model{"fixture": {ID: "fixture"}, "second": {ID: "second"}}},
		Models: func(context.Context, string) (modelapi.LanguageModel, error) { return model, nil }}
	store := session.New(host.Config.Home, session.Meta{Project: workspace.Root, Cwd: workspace.Cwd, Model: "fixture"})
	c, err := host.Open(t.Context(), workspace, store, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := c.Close(); err != nil {
			t.Error(err)
		}
	})
	return c, host
}

func finish(t *testing.T, c *Conversation, mode prompt.Mode, input string) *core.AgentResult {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	defer cancel()
	run, err := c.Start(ctx, mode, input)
	if err != nil {
		t.Fatal(err)
	}
	result, err := run.Wait(ctx)
	if err != nil {
		t.Fatal(err)
	}
	return result
}

type fixtureModel struct {
	DemoModel
	reply func(modelapi.Call) (*modelapi.Response, error)
}

func (m fixtureModel) Stream(_ context.Context, call modelapi.Call) (modelapi.StreamResponse, error) {
	response, err := m.reply(call)
	if err != nil {
		return nil, err
	}
	return func(yield func(modelapi.StreamPart) bool) {
		for _, item := range response.Content {
			switch content := item.(type) {
			case modelapi.ToolCallContent:
				if !yield(modelapi.StreamPart{Type: modelapi.StreamPartTypeToolCall, ID: content.ToolCallID,
					ToolCallName: content.ToolName, ToolCallInput: content.Input}) {
					return
				}
			case modelapi.TextContent:
				if !yield(modelapi.StreamPart{Type: modelapi.StreamPartTypeTextStart, ID: "text"}) ||
					!yield(modelapi.StreamPart{Type: modelapi.StreamPartTypeTextDelta, ID: "text", Delta: content.Text}) ||
					!yield(modelapi.StreamPart{Type: modelapi.StreamPartTypeTextEnd, ID: "text"}) {
					return
				}
			}
		}
		yield(modelapi.StreamPart{Type: modelapi.StreamPartTypeFinish, FinishReason: response.FinishReason, Usage: response.Usage})
	}, nil
}

func toolReply(name string, args any, step int) *modelapi.Response {
	body, _ := json.Marshal(args)
	switch name {
	case "read", "view", "shell", "edit", "write", "codemode", "handoff":
	default:
		body, _ = json.Marshal(map[string]string{"code": fmt.Sprintf("return await tools[%q](%s)", name, body)})
		name = "codemode"
	}
	return &modelapi.Response{Content: modelapi.ResponseContent{modelapi.ToolCallContent{
		ToolCallID: fmt.Sprintf("call_%d", step), ToolName: name, Input: string(body),
	}}, FinishReason: modelapi.FinishReasonToolCalls}
}

func TestCodingLoopUsesRealEditAndShell(t *testing.T) {
	cwd := t.TempDir()
	writeTestFile(t, cwd, "test.txt", "old\n")
	model := fixtureModel{reply: func(call modelapi.Call) (*modelapi.Response, error) {
		var outputs []string
		for _, message := range call.Prompt {
			for _, part := range message.Content {
				if result, ok := modelapi.AsMessagePart[modelapi.ToolResultPart](part); ok {
					text, _ := modelapi.AsToolResultOutputType[modelapi.ToolResultOutputContentText](result.Output)
					outputs = append(outputs, text.Text)
				}
			}
		}
		switch len(outputs) {
		case 0:
			return toolReply("read", map[string]any{"path": "test.txt"}, 1), nil
		case 1:
			if outputs[0] != "old\n" {
				return nil, fmt.Errorf("unexpected read: %q", outputs[0])
			}
			return toolReply("edit", map[string]any{"path": "test.txt", "edits": []map[string]string{{"oldText": "old", "newText": "inserted\nold"}}}, 2), nil
		case 2:
			if !strings.Contains(outputs[1], "Successfully replaced") {
				return nil, fmt.Errorf("insert failed: %s", outputs[1])
			}
			return toolReply("edit", map[string]any{"path": "test.txt", "edits": []map[string]string{{"oldText": "old\n", "newText": ""}}}, 3), nil
		case 3:
			if !strings.Contains(outputs[2], "Successfully replaced") {
				return nil, fmt.Errorf("delete failed: %s", outputs[2])
			}
			return toolReply("edit", map[string]any{"path": "test.txt", "edits": []map[string]string{{"oldText": "inserted", "newText": "new"}}}, 4), nil
		case 4:
			return toolReply("shell", map[string]any{"command": "grep -x new test.txt"}, 5), nil
		case 5:
			if !strings.Contains(outputs[4], "new") {
				return nil, fmt.Errorf("shell did not see edited file: %s", outputs[4])
			}
			return demoText("Verified edit."), nil
		default:
			return nil, fmt.Errorf("unexpected step %d", len(outputs))
		}
	}}
	c, _ := testHost(t, cwd, model)
	if got := finish(t, c, prompt.Execute, "Edit then verify.").Response.Content.Text(); got != "Verified edit." {
		t.Fatalf("response %q", got)
	}
	if content, err := os.ReadFile(filepath.Join(cwd, "test.txt")); err != nil || string(content) != "new\n" {
		t.Fatalf("edited file %q, %v", content, err)
	}
	turns, err := c.Store.Turns()
	if err != nil || len(turns) != 1 || turns[0].Cells[len(turns[0].Cells)-1].Text != "Verified edit." {
		t.Fatalf("turns %+v, %v", turns, err)
	}
}

func TestPlanToolsAndProjectInstructions(t *testing.T) {
	root := t.TempDir()

	padding := strings.Repeat("Follow the fixture rule.\n", 1600)
	writeTestFile(t, root, "AGENTS.md", padding+"project instructions")
	writeTestFile(t, root, "sub/AGENTS.md", "overridden")
	writeTestFile(t, root, "sub/AGENTS.override.md", padding+"nearby instructions")
	writeTestFile(t, root, ".clara/skills/example/SKILL.md", "---\nname: example\ndescription: project skill\n---\nroot secret")
	writeTestFile(t, root, "sub/.clara/skills/example/SKILL.md", "---\nname: example\ndescription: nearer skill\n---\nonly load on request")
	model := fixtureModel{reply: func(call modelapi.Call) (*modelapi.Response, error) {
		dynamic := contextText(call.Prompt)
		if !strings.Contains(dynamic, padding+"global instructions") {
			return nil, fmt.Errorf("missing global instructions")
		}
		for _, expected := range []string{"project instructions", "nearby instructions"} {
			if !strings.Contains(dynamic, padding+expected) {
				return nil, fmt.Errorf("missing complete %s", expected)
			}
		}
		if !strings.Contains(dynamic, "nearer skill") {
			return nil, fmt.Errorf("missing nearer skill")
		}
		for _, hidden := range []string{"overridden", "root secret", "only load on request", "project skill"} {
			if strings.Contains(dynamic, hidden) {
				return nil, fmt.Errorf("unexpected context %s", hidden)
			}
		}
		for _, expected := range []string{"# Command workflow", "Shell runs as the current user", "Current mode: plan", "SSH", "# Delegation"} {
			if !strings.Contains(dynamic, expected) {
				return nil, fmt.Errorf("missing Plan Mode guidance: %s", expected)
			}
		}
		for _, message := range call.Prompt {
			if message.Role == modelapi.MessageRoleTool {
				if !strings.Contains(fmt.Sprint(message.Content), "only load on request") {
					body, _ := json.Marshal(message)
					if !strings.Contains(string(body), "only load on request") {
						return nil, fmt.Errorf("skill tool returned %s", body)
					}
				}
				return demoText("Plan ready."), nil
			}
		}
		return toolReply("read", map[string]any{"path": ".clara/skills/example/SKILL.md"}, 1), nil
	}}
	c, host := testHost(t, filepath.Join(root, "sub"), model)
	writeTestFile(t, host.Config.Home, "AGENTS.md", padding+"global instructions")
	writeTestFile(t, host.Config.Home, "skills/example/SKILL.md", "---\nname: example\ndescription: global skill\n---\nglobal secret")
	plan := c.Call(prompt.Plan)
	for _, item := range c.items {
		info := item.Info()
		switch info.Name {
		case "write", "edit", "clara__plan__update", "update_goal":
			if err := plan.AuthorizeTool(t.Context(), info, modelapi.ToolCall{}); !errs.IsCode(err, errs.CodeForbidden) {
				t.Errorf("Plan Mode authorization for %s: %v", info.Name, err)
			}
		case "shell", "spawn_agent", "subagent_task", "followup_task", "send_message", "wait_agent", "interrupt_agent", "close_agent":
			if err := plan.AuthorizeTool(t.Context(), info, modelapi.ToolCall{}); err != nil {
				t.Errorf("Plan Mode authorization for %s: %v", info.Name, err)
			}

		}
	}
	otherExec := modelapi.ToolInfo{Name: "other_exec", Effect: toolapi.EffectExecute}
	if err := plan.AuthorizeTool(t.Context(), otherExec, modelapi.ToolCall{}); !errs.IsCode(err, errs.CodeForbidden) {
		t.Errorf("Plan Mode authorization for an unrelated execution tool: %v", err)
	}
	finish(t, c, prompt.Plan, "Plan this.")
}

type overflowSummaryModel struct {
	DemoModel
	requests []modelapi.Call
}

func (m *overflowSummaryModel) Generate(ctx context.Context, call modelapi.Call) (*modelapi.Response, error) {
	m.requests = append(m.requests, call)
	if len(m.requests) == 1 {
		return nil, &modelapi.ProviderError{ContextTooLargeErr: true}
	}
	return m.DemoModel.Generate(ctx, call)
}

func TestSummaryInputOverflowKeepsBaseInstructions(t *testing.T) {
	model := new(overflowSummaryModel)
	c, _ := testHost(t, t.TempDir(), model)
	configureModelPrompts(c)
	if err := c.ChangeModel(t.Context(), "fixture", ""); err != nil {
		t.Fatal(err)
	}
	finish(t, c, prompt.Execute, "completed task")
	if err := c.Compact(t.Context()); err != nil {
		t.Fatal(err)
	}
	if len(model.requests) != 2 || len(model.requests[1].Prompt) >= len(model.requests[0].Prompt) {
		t.Fatal("input overflow did not remove old history before retrying")
	}
	base := allRequestsMarker + "\n\n" + prompt.Default("base")
	for _, request := range model.requests {
		checkModelPrompts(t, jsonText(request.Prompt), 1, 0)
		found := 0
		for _, message := range request.Prompt {
			if strings.Contains(session.Text(message), base) {
				found++
			}
		}
		if request.Prompt[0].Role != modelapi.MessageRoleDeveloper || session.Text(request.Prompt[0]) != base || found != 1 {
			t.Fatal("each summary attempt must contain the stable base instructions exactly once")
		}
	}
}

func TestSessionServicesAndFailedOpen(t *testing.T) {
	first, host := testHost(t, t.TempDir(), DemoModel{})
	space := first.Workspace
	store := session.New(host.Config.Home, session.Meta{Project: space.Root, Cwd: space.Cwd})
	second, err := host.Open(t.Context(), space, store, nil)
	if err != nil {
		t.Fatal(err)
	}
	if first.Session == second.Session || first.TerminalManager == second.TerminalManager ||
		first.tasks == second.tasks || first.plan == second.plan || first.activities == second.activities {
		t.Error("sessions share mutable services")
	}
	finish(t, second, prompt.Execute, "second session")
	id := store.Meta().ID
	if err := second.Close(); err != nil {
		t.Fatal(err)
	}
	open := func() *session.Store {
		t.Helper()
		s, err := session.Open(host.Config.Home, id, space.Root)
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	broken := host
	broken.Config.ACP = map[string]setting.ACP{"invalid": {}}
	if c, err := broken.Open(t.Context(), space, open(), nil); err == nil {
		c.Close()
		t.Fatal("invalid external agent accepted")
	} else if !strings.Contains(err.Error(), "external ACP agent needs") {
		t.Fatalf("unexpected startup error: %v", err)
	}
	reopened, err := host.Open(t.Context(), space, open(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	if len(reopened.Session.Messages()) == 0 || len(first.Session.Messages()) != 0 {
		t.Fatal("history crossed session boundaries or was lost after a failed open")
	}
	finish(t, first, prompt.Execute, "first session still works")
}

func TestResumeLockAndForkAfterCompaction(t *testing.T) {
	c, host := testHost(t, t.TempDir(), DemoModel{})
	if err := c.Compact(t.Context()); err == nil {
		t.Fatal("compacted an empty conversation")
	}
	if markers := c.Store.Compactions(); len(markers) != 0 {
		t.Fatalf("failed compaction left markers: %+v", markers)
	}
	finish(t, c, prompt.Execute, "first prompt")
	finish(t, c, prompt.Execute, "second prompt")
	parent := c.Store.Meta()
	if _, err := session.Open(host.Config.Home, parent.ID, parent.Project); err == nil {
		t.Fatal("opened a locked session")
	}
	if err := c.ChangeModel(t.Context(), "second", "high"); err != nil {
		t.Fatal(err)
	}
	if err := c.Compact(t.Context()); err != nil {
		t.Fatal(err)
	}
	if markers := c.Store.Compactions(); len(markers) != 1 || markers[0].AfterTurn != 2 || markers[0].Compaction.DurationMS == nil {
		t.Fatalf("manual compaction timing: %+v", markers)
	}
	if history := c.Session.Messages(); len(history) != 3 || session.Text(history[0]) != "first prompt" || session.Text(history[1]) != "second prompt" || !strings.Contains(session.Text(history[2]), "summarized") {
		t.Fatalf("unexpected compacted history: %v", history)
	}
	child, err := c.Store.Fork(t.Context(), 1)
	if err != nil {
		t.Fatal(err)
	}
	fork, err := host.Open(t.Context(), c.Workspace, child, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer fork.Close()
	if meta := child.Meta(); meta.Parent != parent.ID || meta.Model != "second" || meta.Effort != "high" {
		t.Fatalf("unexpected fork metadata %+v", meta)
	}
	if got := fork.Session.Messages(); len(got) != 2 || session.Text(got[0]) != "first prompt" {
		t.Fatalf("fork did not restore the pre-turn checkpoint: %v", got)
	}
	if archive, err := c.Store.Turns(); err != nil || len(archive) != 2 || archive[1].Prompt != "second prompt" {
		t.Fatalf("parent transcript changed: %+v, %v", archive, err)
	}
	if items, err := session.List(host.Config.Home, "/other"); err != nil || len(items) != 0 {
		t.Fatalf("unrelated project sessions %+v, %v", items, err)
	}
	finish(t, fork, prompt.Execute, "new branch prompt")
	if err := c.Close(); err != nil {
		t.Fatal(err)
	}
	store, err := session.Open(host.Config.Home, parent.ID, parent.Project)
	if err != nil {
		t.Fatal(err)
	}
	resumed, err := host.Open(t.Context(), c.Workspace, store, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer resumed.Close()
	finish(t, resumed, prompt.Execute, "continue the parent")
}

func TestOpenAICompatibleEndpoint(t *testing.T) {
	requests := make(chan string, 2)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Model, ReasoningEffort string
			Stream                 bool
		}
		var payload map[string]json.RawMessage
		if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
			t.Error(err)
		}
		_ = json.Unmarshal(payload["model"], &req.Model)
		_ = json.Unmarshal(payload["reasoning_effort"], &req.ReasoningEffort)
		_ = json.Unmarshal(payload["stream"], &req.Stream)
		requests <- fmt.Sprintf("%s %s %s %t", r.URL.Path, req.Model, req.ReasoningEffort, req.Stream)
		w.Header().Set("Content-Type", "text/event-stream")
		for _, data := range []string{
			`{"id":"x","object":"chat.completion.chunk","created":1,"model":"model-b","choices":[{"index":0,"delta":{"role":"assistant","content":"hello endpoint"},"finish_reason":null}]}`,
			`{"id":"x","object":"chat.completion.chunk","created":1,"model":"model-b","choices":[{"index":0,"delta":{},"finish_reason":"stop"}],"usage":{"prompt_tokens":12,"completion_tokens":4,"total_tokens":16}}`,
			"[DONE]",
		} {
			fmt.Fprintf(w, "data: %s\n\n", data)
		}
	}))
	defer server.Close()
	c, _ := testHost(t, t.TempDir(), DemoModel{})
	c.Host.Config.Endpoint = server.URL + "/v1"
	c.Host.Config.Protocol = "completions"
	c.Host.Config.Models["second"] = setting.Model{ID: "model-b"}
	factory, err := c.Host.Config.Factory()
	if err != nil {
		t.Fatal(err)
	}
	c.Host.Models = factory
	if err := c.ChangeModel(t.Context(), "second", "high"); err != nil {
		t.Fatal(err)
	}
	result := finish(t, c, prompt.Execute, "hello")
	if got := result.Response.Content.Text(); got != "hello endpoint" {
		t.Fatalf("response: %q", got)
	}
	if got := <-requests; got != "/v1/chat/completions model-b high true" {
		t.Fatalf("request: %s", got)
	}
}

func writeTestFile(t *testing.T, root, name, text string) {
	t.Helper()
	path := filepath.Join(root, name)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestAutomaticCompactionKeepsVisibleTurns(t *testing.T) {
	var reported int64
	model := compactionRunModel{}
	model.summarize = func(ctx context.Context, call modelapi.Call) (*modelapi.Response, error) {
		checkModelPrompts(t, jsonText(call.Prompt), 1, 0)
		return model.DemoModel.Generate(ctx, call)
	}
	model.reply = func(call modelapi.Call) (*modelapi.Response, error) {
		checkModelPrompts(t, jsonText(call.Prompt), 1, 1)
		response := demoText("Short response.")
		response.Usage = modelapi.Usage{InputTokens: reported, TotalTokens: reported}
		return response, nil
	}
	c, _ := testHost(t, t.TempDir(), model)
	configureModelPrompts(c)
	prepare := c.Call(prompt.Execute).PrepareStep
	_, prepared, err := prepare(t.Context(), core.PrepareStepFunctionOptions{})
	if err != nil {
		t.Fatal(err)
	}
	definitions := make([]modelapi.ToolInfo, 0, len(prepared.Tools))
	for _, item := range prepared.Tools {
		definitions = append(definitions, item.Info())
	}
	estimate, err := prompt.Measure("", prepared.Messages, definitions)
	if err != nil {
		t.Fatal(err)
	}
	profile := c.Host.Config.Models["fixture"]
	profile.ContextWindow = 2 * (estimate.Tokens + 4500)
	reported = profile.ContextWindow / 2
	profile.MaxOutputTokens = 1
	profile.Compaction = setting.Compaction{ReserveTokens: new(profile.ContextWindow / 2), BackgroundTokens: new(int64(0)), KeepRecentTokens: new(int64(0))}
	c.Host.Config.Models["fixture"] = profile
	if err := c.ChangeModel(t.Context(), "fixture", ""); err != nil {
		t.Fatal(err)
	}
	first, second := strings.Repeat("a", 7000), strings.Repeat("b", 6000)
	finish(t, c, prompt.Execute, first)
	finish(t, c, prompt.Execute, second)
	messages := c.Session.Messages()
	if n := len(messages); n < 4 || session.Text(messages[n-4]) != "Prior conversation handoff:\nEarlier conversation summarized." ||
		session.Text(messages[n-3]) != "Short response." || session.Text(messages[n-2]) != second {
		t.Fatal("expected the latest answer and the pending submission after the handoff")
	}
	turns, err := c.Store.Turns()
	if err != nil || len(turns) != 2 || turns[0].Prompt != first || turns[1].Prompt != second {
		t.Fatalf("original prompts were not archived: %d turns, %v", len(turns), err)
	}
	for i, turn := range turns {
		var compactions []session.Cell
		for _, cell := range turn.Cells {
			if cell.Kind == session.ContextCompactedKind {
				compactions = append(compactions, cell)
			}
		}
		if len(compactions) != i || i == 1 && (compactions[0].Compaction == nil || compactions[0].Compaction.DurationMS == nil) {
			t.Fatalf("turn %d compaction timing: %+v", i, compactions)
		}
		for _, cell := range turnView(turn, nil).Cells {
			if cell.Kind == session.ContextCompactedKind {
				t.Fatal("terminal compaction marker leaked into ACP history")
			}
		}
	}
	fork, err := c.Store.Fork(t.Context(), 1)
	if err != nil {
		t.Fatal(err)
	}
	defer fork.Close()
	checkpoint, err := fork.Load(t.Context(), fork.Meta().ID)
	if err != nil || len(checkpoint.Messages) != 2 || session.Text(checkpoint.Messages[0]) != first {
		t.Fatalf("original context missing from fork: %d messages, %v", len(checkpoint.Messages), err)
	}
}

func TestPreTurnCompactionIncludesPendingInput(t *testing.T) {
	model := fixtureModel{reply: func(modelapi.Call) (*modelapi.Response, error) {
		response := demoText("ok")
		response.Usage = modelapi.Usage{InputTokens: 36_899, OutputTokens: 1, TotalTokens: 36_900}
		return response, nil
	}}
	c, _ := testHost(t, t.TempDir(), model)
	profile := c.Host.Config.Models["fixture"]
	profile.ContextWindow = 100_000
	profile.MaxOutputTokens = 40_000
	profile.Compaction.KeepRecentTokens = new(int64(1))
	c.Host.Config.Models["fixture"] = profile
	if err := c.ChangeModel(t.Context(), "fixture", ""); err != nil {
		t.Fatal(err)
	}
	// Neither the prior report nor this submission alone exceeds the blocking threshold.
	first := strings.Repeat("a", 80_000)
	second := strings.Repeat("b", 250_000)
	finish(t, c, prompt.Execute, first)
	finish(t, c, prompt.Execute, second)
	messages := c.Session.Messages()
	if len(messages) < 3 || session.Text(messages[len(messages)-2]) != second || !slices.ContainsFunc(messages, func(message modelapi.Message) bool {
		return message.Metadata != nil && message.Metadata.Kind == "handoff"
	}) {
		t.Fatal("new submission did not trigger compaction or was lost")
	}
}

func TestLocalToolOutputCrossesThresholdBeforeFollowUp(t *testing.T) {
	const threshold = 50_000
	steps := 0
	model := fixtureModel{reply: func(call modelapi.Call) (*modelapi.Response, error) {
		steps++
		switch steps {
		case 1:
			response := toolReply("clara__plan__get", struct{}{}, steps)
			response.Usage = modelapi.Usage{TotalTokens: threshold - 1}
			return response, nil
		case 2:
			if !slices.ContainsFunc(call.Prompt, func(message modelapi.Message) bool {
				return message.Metadata != nil && message.Metadata.Kind == "handoff"
			}) {
				return nil, errors.New("the local tool result should have triggered compaction")
			}
			response := demoText("done")
			response.Usage = modelapi.Usage{TotalTokens: threshold}
			return response, nil
		default:
			return nil, errors.New("unexpected model step after a final answer")
		}
	}}
	c, _ := testHost(t, t.TempDir(), model)
	profile := c.Host.Config.Models["fixture"]
	profile.ContextWindow = 2 * threshold
	profile.Compaction = setting.Compaction{ReserveTokens: new(profile.ContextWindow / 2), BackgroundTokens: new(int64(0)), KeepRecentTokens: new(int64(0))}
	c.Host.Config.Models["fixture"] = profile
	if err := c.ChangeModel(t.Context(), "fixture", ""); err != nil {
		t.Fatal(err)
	}
	if response := finish(t, c, prompt.Execute, "Check the plan."); response.Response.Content.Text() != "done" || steps != 2 {
		t.Fatal("unexpected final response or number of steps", steps)
	}
	turns, err := c.Store.Turns()
	if err != nil || len(turns) != 1 {
		t.Fatal(err, turns)
	}
	compactions := 0
	for _, cell := range turns[0].Cells {
		if cell.Kind == session.ContextCompactedKind {
			compactions++
		}
	}
	if compactions != 1 {
		t.Fatalf("expected one mid-turn compaction, got %d", compactions)
	}
}

func TestWorkspacePathsAndSkillResources(t *testing.T) {
	root := t.TempDir()

	writeTestFile(t, root, "target.txt", "root content")
	writeTestFile(t, root, "sub/child/keep.txt", "child content")
	writeTestFile(t, root, "sub/.clara/skills/demo/SKILL.md", "---\nname: demo\ndescription: resource test\n---\nRead refs/guide.txt")
	writeTestFile(t, root, "sub/.clara/skills/demo/refs/guide.txt", "resource content")
	space, err := ResolveWorkspace(filepath.Join(root, "sub"))
	if err != nil {
		t.Fatal(err)
	}
	files := filestool.New(space.toolFS())
	body, _ := json.Marshal(map[string]string{"path": filepath.Join(root, "target.txt")})
	reply, err := files.Read().Run(t.Context(), modelapi.ToolCall{Input: string(body)})
	if err != nil || reply.IsError || reply.Content != "root content" {
		t.Fatalf("absolute file path %+v %v", reply, err)
	}
	localRunner := runner{workspace: space, local: shell.NewLocal()}
	process, err := localRunner.Start(t.Context(), shell.Spec{Command: "pwd", Workdir: "child"})
	if err != nil {
		t.Fatal(err)
	}
	defer process.Close()
	poll, err := process.Poll(t.Context(), time.Second)
	if err != nil || !strings.Contains(poll.Output, filepath.Join(space.Cwd, "child")) {
		t.Fatalf("relative shell workdir %+v %v", poll, err)
	}
	if process, err := localRunner.Start(t.Context(), shell.Spec{Command: "pwd", Workdir: "../../outside"}); err == nil {
		process.Close()
		t.Fatal("workdir escaped the project")
	}
	catalog, err := space.skills(t.Context(), t.TempDir())
	if err != nil || len(catalog) != 1 || catalog[0].Source == "" {
		t.Fatalf("skills %+v %v", catalog, err)
	}
	body, _ = json.Marshal(map[string]string{"path": filepath.Join(catalog[0].Source, "refs", "guide.txt")})
	reply, err = files.Read().Run(t.Context(), modelapi.ToolCall{Input: string(body)})
	if err != nil || reply.IsError || reply.Content != "resource content" {
		t.Fatalf("skill file %+v %v", reply, err)
	}
}

func TestUsageRestoresWithoutDoubleCounting(t *testing.T) {
	c, host := testHost(t, t.TempDir(), DemoModel{})
	finish(t, c, prompt.Execute, "first")
	finish(t, c, prompt.Execute, "second")
	meta := c.Store.Meta()
	if meta.LastUsage == nil || meta.LastUsage.TotalTokens != 15 || meta.TotalUsage.TotalTokens != 30 {
		t.Fatalf("usage %+v", meta)
	}
	if err := c.Close(); err != nil {
		t.Fatal(err)
	}
	store, err := session.Open(host.Config.Home, meta.ID, meta.Project)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if got := store.Meta(); got.LastUsage == nil || got.LastUsage.TotalTokens != 15 || got.TotalUsage.TotalTokens != 30 {
		t.Fatalf("restored usage %+v", got)
	}
	if err := store.InvalidateContext(); err != nil {
		t.Fatal(err)
	}
	if store.Meta().LastUsage != nil {
		t.Fatal("context was not invalidated")
	}
}

func TestActiveTurnCompactionContinuesWithoutReplayingTools(t *testing.T) {
	const task = "Check the plan repeatedly and report."
	steps := 0
	var compacted bool
	model := fixtureModel{reply: func(call modelapi.Call) (*modelapi.Response, error) {
		steps++
		var hasTask, hasHandoff, hasLatest bool
		for _, message := range call.Prompt {
			hasTask = hasTask || session.Text(message) == task
			hasHandoff = hasHandoff || strings.Contains(session.Text(message), "Earlier conversation summarized.")
			for _, part := range message.Content {
				if result, ok := modelapi.AsMessagePart[modelapi.ToolResultPart](part); ok && result.ToolCallID == fmt.Sprintf("call_%d", steps-1) {
					hasLatest = true
				}
			}
		}
		if !hasTask || steps > 1 && !hasLatest && !hasHandoff {
			return nil, errors.New("original task, latest tool result, or its summary is missing")
		}
		compacted = compacted || hasHandoff
		if steps == 5 {
			return demoText("Verified."), nil
		}
		response := toolReply("clara__plan__get", struct{}{}, steps)
		response.Content = append(modelapi.ResponseContent{modelapi.TextContent{Text: strings.Repeat("x", 4000)}}, response.Content...)
		return response, nil
	}}
	c, _ := testHost(t, t.TempDir(), model)
	_, prepared, err := c.Call(prompt.Execute).PrepareStep(t.Context(), core.PrepareStepFunctionOptions{})
	if err != nil {
		t.Fatal(err)
	}
	estimate, err := prompt.Measure("", prepared.Messages, core.CodeModeDefinitions(prepared.Tools))
	if err != nil {
		t.Fatal(err)
	}
	profile := c.Host.Config.Models["fixture"]
	profile.ContextWindow = 2 * (estimate.Tokens + 3300)
	profile.MaxOutputTokens = 1
	profile.Compaction = setting.Compaction{ReserveTokens: new(profile.ContextWindow / 2), BackgroundTokens: new(int64(0)), KeepRecentTokens: new(int64(0))}
	c.Host.Config.Models["fixture"] = profile
	if err := c.ChangeModel(t.Context(), "fixture", ""); err != nil {
		t.Fatal(err)
	}
	if result := finish(t, c, prompt.Execute, task); result.Response.Content.Text() != "Verified." || !compacted || steps != 5 {
		t.Fatalf("active turn did not finish normally after compaction: %v, steps %d", compacted, steps)
	}
	turns, err := c.Store.Turns()
	if err != nil || len(turns) != 1 || turns[0].Prompt != task {
		t.Fatalf("compaction changed the visible turn: %v", err)
	}
}

type delayedFinalCheckpoint struct{ *core.MemoryStore }

func (s delayedFinalCheckpoint) Save(ctx context.Context, state core.State) error {
	if state.ActiveRun == "" && state.Revision > 1 {
		time.Sleep(15 * time.Second)
	}
	return s.MemoryStore.Save(ctx, state)
}

func TestConversationCloseWaitsForConfiguredCheckpoint(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := &Conversation{Store: session.New("", session.Meta{}), cancel: func() {}}
		c.Host.Config.Timeouts.SessionWriteSeconds = 20
		ctx := core.WithToolLimits(t.Context(), c.Host.toolLimits(c.Store))
		store := delayedFinalCheckpoint{core.NewMemoryStore()}
		conversation, err := core.NewSession(ctx, core.NewAgent(DemoModel{}), store)
		if err != nil {
			t.Fatal(err)
		}
		c.Session = conversation
		if _, err := conversation.Start(ctx, core.AgentStreamCall{Prompt: "CANCEL_SLOW_TURN"}); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		start := time.Now()
		if err := c.Close(); err != nil {
			t.Fatal(err)
		}
		if elapsed := time.Since(start); elapsed != 15*time.Second {
			t.Fatalf("close returned after %v", elapsed)
		}
		state, err := store.Load(ctx, conversation.ID())
		if err != nil || state.ActiveRun != "" {
			t.Fatalf("final checkpoint unavailable: active %s, %v", state.ActiveRun, err)
		}
	})
}

func TestACPExplicitServerDeadlineWins(t *testing.T) {
	c := &Conversation{}
	c.Host.Config.ACP = map[string]setting.ACP{"helper": {ConnectTimeoutSec: 3600}}
	for _, name := range []string{"clara__subagent__list", "clara__subagent__spawn"} {
		c.Host.Config.Tools.Timeouts = map[string]int{name: 120}
		item := modelapi.NewAgentTool(name, "fixture", func(context.Context, struct{}, modelapi.ToolCall) (modelapi.ToolResponse, error) {
			return modelapi.ToolResponse{}, nil
		})
		tools := c.configureTools([]modelapi.AgentTool{item}, setting.Model{})
		if got := tools[0].(configuredTool).CallTimeout(modelapi.ToolCall{Input: `{"role":"helper"}`}); got != time.Hour {
			t.Fatalf("server deadline lost for %s: %v", name, got)
		}
	}
}
