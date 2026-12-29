package agent

import (
	"bytes"
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"clara/ent/cloud/run"
	"clara/pkg/model"
	"clara/pkg/tool"
)

func TestStoppedToolResultsReachNextModelCall(t *testing.T) {
	s, _, page := testKnowledge(t, "original wiki text\n")
	ctx := t.Context()
	chat, err := s.CreateInProject(ctx, "one", "Page", false, "", "", testPageChatMeta(page.ID))
	if err != nil {
		t.Fatal(err)
	}
	submitTest(t, s, chat.ID, "first", "steer")
	j := nextJob(t, s, chat.ID)
	state, err := s.begin(ctx, j)
	if err != nil || state == nil {
		t.Fatalf("begin: %v", err)
	}
	if _, err := s.receive(ctx, j, state); err != nil {
		t.Fatal(err)
	}
	state.Staged = []model.Message{{Role: model.MessageRoleAssistant, Content: []model.MessagePart{
		model.ToolCallPart{ToolCallID: "wiki", ToolName: "write", Input: `{"content":"private-wiki-arguments"}`},
		model.ToolCallPart{ToolCallID: "saved", ToolName: "read", Input: "{}"},
		model.ToolCallPart{ToolCallID: "lost", ToolName: "read", Input: "{}"},
		model.ToolCallPart{ToolCallID: "not-started", ToolName: "shell", Input: "{}"},
		model.ToolCallPart{ToolCallID: "unknown", ToolName: "shell", Input: "{}"},
		model.ToolCallPart{ToolCallID: "provider", ToolName: "web_search", ProviderExecuted: true},
		model.ToolResultPart{ToolCallID: "provider", ProviderExecuted: true},
		model.ToolResultPart{ToolCallID: "orphan-provider", ProviderExecuted: true},
	}}}
	state.Effects = map[string]bool{"wiki": true, "unknown": true}
	state.ReadCalls = map[string]bool{"saved": true, "lost": true}
	state.saveToolResult(model.ToolResultPart{
		ToolCallID: "saved", Output: model.ToolResultOutputContentText{Text: "durable stdout"},
	})
	state.saveToolResult(model.ToolResultPart{
		ToolCallID: "orphan", Output: model.ToolResultOutputContentText{Text: "orphan stdout"},
	})
	if err := s.save(ctx, j, state); err != nil {
		t.Fatal(err)
	}
	node, err := s.Blobs.LibraryEntry(ctx, "one", page.ID)
	if err != nil {
		t.Fatal(err)
	}
	location := node.Path
	doc, digest, err := s.Blobs.ReadVersion(ctx, "one", location)
	if err != nil {
		t.Fatal(err)
	}
	doc = bytes.Replace(doc, []byte("original wiki text"), []byte("committed wiki text"), 1)
	if err := s.Blobs.WriteIfMatch(ctx, "one", location, doc, 0600, false, digest); err != nil {
		t.Fatal(err)
	}
	if err := s.Stop(ctx, "one", chat.ID, false, j.turn); err != nil {
		t.Fatal(err)
	}
	stopped, err := s.DB.Run.Get(ctx, j.turn)
	if err != nil || stopped.State != run.StateInterrupted {
		t.Fatalf("stop with an unknown effect: %v, %v", stopped, err)
	}
	if offered, _ := continueTestTarget(t, s, chat); offered != "" {
		t.Fatalf("unconfirmed turn offered for continuation: %s", offered)
	}
	if err := s.ConfirmInterrupted(ctx, "one", chat.ID, j.turn); err != nil {
		t.Fatal(err)
	}
	turn, sequence := continueTestTarget(t, s, chat)
	if turn != j.turn || sequence == 0 {
		t.Fatalf("confirmed continuation target = %s/%d", turn, sequence)
	}
	if err := s.ContinueTurn(ctx, "one", chat.ID, turn, sequence, nil); err != nil {
		t.Fatal(err)
	}
	probe := &capturedPromptModel{}
	s.Model = probe
	resumed := nextJob(t, s, chat.ID)
	if resumed.turn != j.turn {
		t.Fatalf("confirmation started a different turn: %s", resumed.turn)
	}
	if err := s.run(ctx, resumed); err != nil {
		t.Fatal(err)
	}
	if len(probe.calls) == 0 {
		t.Fatal("the next turn never reached the model")
	}
	calls, ids, results := recoveredToolExchange(t, probe.calls[0].Prompt)
	want := []string{"wiki", "saved", "lost", "not-started", "unknown"}
	if !slices.Equal(calls, want) || !slices.Equal(ids, want) {
		t.Fatalf("local calls %v and results %v do not match %v", calls, ids, want)
	}
	if !strings.Contains(results["wiki"], "Continue without repeating this tool call") || results["saved"] != "durable stdout" ||
		results["lost"] != toolResultLost || results["not-started"] != toolNotDispatched ||
		!strings.Contains(results["unknown"], "Continue without repeating this tool call") {
		t.Fatalf("incorrect recovered results: %v", results)
	}
}

func TestPlanCommandCheckpointsBeforeDispatch(t *testing.T) {
	s, root, _ := setupAgentSSHWorkspace(t, nil)
	ctx := t.Context()
	chat := ordinaryTest(t, s)
	s.DB.Conversation.UpdateOneID(chat.ID).SetCwd("sftp://fixture" + root).ExecX(ctx)
	if err := s.SetPlanMode(ctx, "one", chat.ID, true); err != nil {
		t.Fatal(err)
	}
	submitTest(t, s, chat.ID, "Inspect the workspace", "steer")
	j := nextJob(t, s, chat.ID)
	state, err := s.begin(ctx, j)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.receive(ctx, j, state); err != nil {
		t.Fatal(err)
	}
	work, cancel := context.WithCancel(ctx)
	defer cancel()
	tools, cwd := s.assembleTools(j)
	shell := knowledgeFixtureTool(t, tools, "shell")
	interrupted := callTool{Tool: shell, invoke: func(ctx context.Context, call model.ToolCall) (tool.Result, error) {
		result, err := shell.Run(ctx, call)
		if err != nil || !strings.Contains(result.Content, "Exit 0") || !strings.Contains(result.Content, "fixture") {
			t.Errorf("plan shell invocation: %+v, %v", result, err)
		}
		cancel()
		return result, err
	}}
	language := &capturedPromptModel{reply: func(_ context.Context, _ model.Call, step int) (model.StreamResponse, error) {
		if step > 1 {
			return nil, errors.New("plan shell never started")
		}
		return knowledgeFixtureCall(t, "shell", map[string]any{"command": "printf fixture"}), nil
	}}
	if err := s.streamModel(work, j, state, language, []tool.Tool{interrupted}, cwd, codingRole); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected interruption before saving the result: %v", err)
	}
	recovered, err := s.begin(ctx, j)
	if err != nil {
		t.Fatal(err)
	}
	if !recovered.Effects["shell-fixture"] || !recovered.recoverPending() {
		t.Fatal("lost plan command outcome was treated as an undispatched tool")
	}
}

func TestStoppedParallelReadResultsDoNotRequireConfirmation(t *testing.T) {
	s := testService(t)
	ctx, timeout := context.WithTimeout(t.Context(), 10*time.Second)
	defer timeout()
	chat, err := s.Create(ctx, "one", "", false)
	if err != nil {
		t.Fatal(err)
	}
	submitTest(t, s, chat.ID, "read two things", "steer")
	j := nextJob(t, s, chat.ID)
	work, cancel, ok := s.acquire(ctx, j)
	if !ok {
		t.Fatal("acquire")
	}
	defer cancel()
	fast, slow := make(chan struct{}), make(chan struct{})
	read := tool.Func(tool.Definition{Name: "read", Effects: []tool.Effect{tool.EffectRead}, ParallelSafe: true},
		func(ctx context.Context, input struct {
			Slow bool `json:"slow"`
		}) (tool.Result, error) {
			if input.Slow {
				close(slow)
				<-ctx.Done()
				return tool.Result{}, ctx.Err()
			}
			close(fast)
			return tool.TextResult("completed but not checkpointed"), nil
		})
	language := &capturedPromptModel{reply: func(context.Context, model.Call, int) (model.StreamResponse, error) {
		return residentPartsStream(
			model.StreamPart{Type: model.StreamPartTypeToolCall, ID: "slow", ToolCallName: "read", ToolCallInput: `{"slow":true}`},
			model.StreamPart{Type: model.StreamPartTypeToolCall, ID: "fast", ToolCallName: "read", ToolCallInput: `{"slow":false}`},
			model.StreamPart{Type: model.StreamPartTypeFinish, FinishReason: model.FinishReasonToolCalls},
		), nil
	}}
	stream := func(ctx context.Context, j job, state *checkpoint, language model.LanguageModel) error {
		return s.streamModel(ctx, j, state, language, []tool.Tool{read}, func() string { return "local:///" }, codingRole)
	}
	done := make(chan error, 1)
	s.Model = language
	go func() {
		err := s.execute(work, j, stream, nil)
		s.release(j, cancel)
		done <- err
	}()
	for _, started := range []chan struct{}{slow, fast} {
		select {
		case <-started:
		case err := <-done:
			t.Fatalf("read tools did not dispatch in parallel: %v", err)
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
	}
	if err := s.Stop(ctx, "one", chat.ID, false, j.turn); err != nil {
		t.Fatal(err)
	}
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatalf("the model run did not observe cancellation: %v", err)
	}
	stopped, err := s.DB.Run.Get(ctx, j.turn)
	if err != nil || stopped.State != run.StateStopped {
		t.Fatalf("read interruption required confirmation: %v, %v", stopped, err)
	}
	turn, sequence := continueTestTarget(t, s, chat)
	if turn != j.turn || sequence == 0 {
		t.Fatalf("stopped continuation target = %s/%d", turn, sequence)
	}
	if _, err := s.Regenerate(ctx, "one", chat.ID, turn, "", nil, nil); !errors.Is(err, ErrStaleRetry) {
		t.Fatalf("stopped tool run could be regenerated: %v", err)
	}
	if err := s.ContinueTurn(ctx, "one", chat.ID, turn, sequence, nil); err != nil {
		t.Fatal(err)
	}
	probe := &capturedPromptModel{}
	s.Model = probe
	resumed := nextJob(t, s, chat.ID)
	if resumed.turn != j.turn {
		t.Fatalf("continue started a different turn: %s", resumed.turn)
	}
	if err := s.run(ctx, resumed); err != nil {
		t.Fatal(err)
	}
	if len(probe.calls) == 0 {
		t.Fatal("the next turn never reached the model")
	}
	calls, ids, results := recoveredToolExchange(t, probe.calls[0].Prompt)
	want := []string{"slow", "fast"}
	if !slices.Equal(calls, want) || !slices.Equal(ids, want) || results["slow"] != toolResultLost || results["fast"] != toolResultLost {
		t.Fatalf("local calls %v and results %v did not recover in order: %v", calls, ids, results)
	}
}

func TestStoppedToolRecoveryKeepsLargeExchangeAndPromptWindow(t *testing.T) {
	s := testService(t)
	ctx := t.Context()
	chat, err := s.Create(ctx, "one", "", false)
	if err != nil {
		t.Fatal(err)
	}
	submitTest(t, s, chat.ID, "previous prompt", "steer")
	j := nextJob(t, s, chat.ID)
	state, err := s.begin(ctx, j)
	if err != nil || state == nil {
		t.Fatalf("begin: %v", err)
	}
	if _, err := s.receive(ctx, j, state); err != nil {
		t.Fatal(err)
	}
	call := model.ToolCallPart{ToolCallID: "oversize", ToolName: "shell", Input: `{"command":"` + strings.Repeat("x", 48<<20) + `"}`}
	state.PromptWindow = []byte(`{"Version":2,"Entries":[],"RequestSignature":"` + strings.Repeat("y", 8<<20) + `"}`)
	state.Staged = []model.Message{{Role: model.MessageRoleAssistant, Content: []model.MessagePart{call}}}
	state.Effects = map[string]bool{call.ToolCallID: true}
	if err := s.save(ctx, j, state); err != nil {
		t.Fatal(err)
	}
	if err := s.Stop(ctx, "one", chat.ID, false, j.turn); err != nil {
		t.Fatal(err)
	}
	current, err := s.DB.Run.Get(ctx, j.turn)
	if err != nil {
		t.Fatal(err)
	}
	if current.State != run.StateInterrupted || current.Acknowledged {
		t.Fatalf("oversize recovery state = %s, acknowledged = %t", current.State, current.Acknowledged)
	}
	recovered, err := readRunCheckpoint(ctx, s.DB.Client, j.conversation, current.Checkpoint)
	if err != nil {
		t.Fatal(err)
	}
	if len(recovered.Staged) != 0 || len(recovered.History) != len(state.History)+2 || !bytes.Equal(recovered.PromptWindow, state.PromptWindow) {
		t.Fatalf("incomplete recovery: %d staged, %d history, %d window bytes", len(recovered.Staged), len(recovered.History), len(recovered.PromptWindow))
	}
	calls, ids, results := recoveredToolExchange(t, recovered.History)
	if !slices.Equal(calls, []string{call.ToolCallID}) || !slices.Equal(ids, calls) || results[call.ToolCallID] != toolOutcomeUnknown {
		t.Fatalf("lost interrupted call: %v, %v, %v", calls, ids, results)
	}
	got, ok := model.AsMessagePart[model.ToolCallPart](recovered.History[len(state.History)].Content[0])
	if !ok || got.Input != call.Input {
		t.Fatal("recovered tool arguments changed")
	}
}

func recoveredToolExchange(t *testing.T, prompt []model.Message) (calls, ids []string, results map[string]string) {
	t.Helper()
	results = make(map[string]string)
	for _, message := range prompt {
		for _, part := range message.Content {
			if call, ok := model.AsMessagePart[model.ToolCallPart](part); ok && !call.ProviderExecuted {
				if message.Role != model.MessageRoleAssistant || call.ToolCallID == "wiki" && call.Input != `{"content":"private-wiki-arguments"}` {
					t.Errorf("invalid recovered call: %+v", call)
				}
				calls = append(calls, call.ToolCallID)
			}
			result, ok := model.AsMessagePart[model.ToolResultPart](part)
			if !ok {
				continue
			}
			if result.ProviderExecuted {
				if message.Role != model.MessageRoleAssistant || result.ToolCallID != "provider" {
					t.Errorf("provider result leaked into local tool results: %+v", result)
				}
				continue
			}
			if message.Role != model.MessageRoleTool {
				t.Errorf("invalid local tool result role: %v", message.Role)
			}
			ids = append(ids, result.ToolCallID)
			switch output := result.Output.(type) {
			case model.ToolResultOutputContentText:
				results[result.ToolCallID] = output.Text
			case model.ToolResultOutputContentError:
				results[result.ToolCallID] = output.Error.Error()
			default:
				t.Errorf("unexpected tool result: %+v", result)
			}
		}
	}
	return
}
