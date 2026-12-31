package recovery_test

import (
	"bytes"
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"clara/ent/cloud/run"
	"clara/internal/selected/agent/cloud/agenttest"
	chats "clara/internal/selected/chat/cloud"
	"clara/internal/selected/chat/cloud/checkpoint"
	"clara/internal/selected/chat/cloud/roles"
	turnstate "clara/internal/selected/chat/cloud/turn"
	"clara/pkg/model"
	"clara/pkg/tool"
)

func TestStoppedToolResultsReachNextModelCall(t *testing.T) {
	s, _, page := agenttest.TestKnowledge(t, "original wiki text\n")
	ctx := t.Context()
	chat, err := s.Conversations.CreateInProject(ctx, "one", "Page", false, "", "", agenttest.TestPageChatMeta(page.ID))
	if err != nil {
		t.Fatal(err)
	}
	agenttest.SubmitTest(t, s, chat.ID, "first", "steer")
	j := agenttest.NextJob(t, s, chat.ID)
	state, err := s.Execution.Begin(ctx, j)
	if err != nil || state == nil {
		t.Fatalf("begin: %v", err)
	}
	if _, err := s.Execution.Receive(ctx, j, state); err != nil {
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
	state.SaveToolResult(model.ToolResultPart{
		ToolCallID: "saved", Output: model.ToolResultOutputContentText{Text: "durable stdout"},
	})
	state.SaveToolResult(model.ToolResultPart{
		ToolCallID: "orphan", Output: model.ToolResultOutputContentText{Text: "orphan stdout"},
	})
	if err := s.Checkpoint.Save(ctx, j, state); err != nil {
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
	if err := s.Conversations.Stop(ctx, "one", chat.ID, false, j.Turn); err != nil {
		t.Fatal(err)
	}
	stopped, err := s.DB.Run.Get(ctx, j.Turn)
	if err != nil || stopped.State != run.StateInterrupted {
		t.Fatalf("stop with an unknown effect: %v, %v", stopped, err)
	}
	if offered, _ := agenttest.ContinueTestTarget(t, s, chat); offered != "" {
		t.Fatalf("unconfirmed turn offered for continuation: %s", offered)
	}
	if err := s.Conversations.ConfirmInterrupted(ctx, "one", chat.ID, j.Turn); err != nil {
		t.Fatal(err)
	}
	turn, sequence := agenttest.ContinueTestTarget(t, s, chat)
	if turn != j.Turn || sequence == 0 {
		t.Fatalf("confirmed continuation target = %s/%d", turn, sequence)
	}
	if err := s.Conversations.ContinueTurn(ctx, "one", chat.ID, turn, sequence, nil); err != nil {
		t.Fatal(err)
	}
	probe := &agenttest.CapturedPromptModel{}
	s.Model = probe
	resumed := agenttest.NextJob(t, s, chat.ID)
	if resumed.Turn != j.Turn {
		t.Fatalf("confirmation started a different turn: %s", resumed.Turn)
	}
	if err := s.Execution.Run(ctx, resumed); err != nil {
		t.Fatal(err)
	}
	if len(probe.Calls) == 0 {
		t.Fatal("the next turn never reached the model")
	}
	calls, ids, results := agenttest.RecoveredToolExchange(t, probe.Calls[0].Prompt)
	want := []string{"wiki", "saved", "lost", "not-started", "unknown"}
	if !slices.Equal(calls, want) || !slices.Equal(ids, want) {
		t.Fatalf("local calls %v and results %v do not match %v", calls, ids, want)
	}
	if !strings.Contains(results["wiki"], "Continue without repeating this tool call") || results["saved"] != "durable stdout" ||
		results["lost"] != checkpoint.ToolResultLost || results["not-started"] != checkpoint.ToolNotDispatched ||
		!strings.Contains(results["unknown"], "Continue without repeating this tool call") {
		t.Fatalf("incorrect recovered results: %v", results)
	}
}

func TestPlanCommandCheckpointsBeforeDispatch(t *testing.T) {
	s, root, _ := agenttest.SetupAgentSSHWorkspace(t, nil)
	ctx := t.Context()
	chat := agenttest.OrdinaryTest(t, s)
	s.DB.Conversation.UpdateOneID(chat.ID).SetCwd("sftp://fixture" + root).ExecX(ctx)
	if err := s.Conversations.SetPlanMode(ctx, "one", chat.ID, true); err != nil {
		t.Fatal(err)
	}
	agenttest.SubmitTest(t, s, chat.ID, "Inspect the workspace", "steer")
	j := agenttest.NextJob(t, s, chat.ID)
	state, err := s.Execution.Begin(ctx, j)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Execution.Receive(ctx, j, state); err != nil {
		t.Fatal(err)
	}
	work, cancel := context.WithCancel(ctx)
	defer cancel()
	tools, cwd := s.Tools.Assemble(j)
	shell := agenttest.KnowledgeFixtureTool(t, tools, "shell")
	interrupted := tool.WithRun(shell, func(ctx context.Context, call model.ToolCall) (tool.Result, error) {
		result, err := shell.Run(ctx, call)
		if err != nil || !strings.Contains(result.Content, "Exit 0") || !strings.Contains(result.Content, "fixture") {
			t.Errorf("plan shell invocation: %+v, %v", result, err)
		}
		cancel()
		return result, err
	})
	language := &agenttest.CapturedPromptModel{Reply: func(_ context.Context, _ model.Call, step int) (model.StreamResponse, error) {
		if step > 1 {
			return nil, errors.New("plan shell never started")
		}
		return agenttest.KnowledgeFixtureCall(t, "shell", map[string]any{"command": "printf fixture"}), nil
	}}
	if err := s.Execution.StreamModel(work, j, state, language, []tool.Tool{interrupted}, cwd, roles.CodingRole); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected interruption before saving the result: %v", err)
	}
	recovered, err := s.Execution.Begin(ctx, j)
	if err != nil {
		t.Fatal(err)
	}
	if !recovered.Effects["shell-fixture"] || !recovered.RecoverPending() {
		t.Fatal("lost plan command outcome was treated as an undispatched tool")
	}
}

func TestStoppedParallelReadResultsDoNotRequireConfirmation(t *testing.T) {
	s := agenttest.New(t)
	ctx, timeout := context.WithTimeout(t.Context(), 10*time.Second)
	defer timeout()
	chat, err := s.Conversations.Create(ctx, "one", "", false)
	if err != nil {
		t.Fatal(err)
	}
	agenttest.SubmitTest(t, s, chat.ID, "read two things", "steer")
	j := agenttest.NextJob(t, s, chat.ID)
	work, cancel, ok := s.Scheduler.Acquire(ctx, j.Identity)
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
	language := &agenttest.CapturedPromptModel{Reply: func(context.Context, model.Call, int) (model.StreamResponse, error) {
		return agenttest.ResidentPartsStream(
			model.StreamPart{Type: model.StreamPartTypeToolCall, ID: "slow", ToolCallName: "read", ToolCallInput: `{"slow":true}`},
			model.StreamPart{Type: model.StreamPartTypeToolCall, ID: "fast", ToolCallName: "read", ToolCallInput: `{"slow":false}`},
			model.StreamPart{Type: model.StreamPartTypeFinish, FinishReason: model.FinishReasonToolCalls},
		), nil
	}}
	stream := func(ctx context.Context, j turnstate.Job, state *checkpoint.State, language model.LanguageModel) error {
		return s.Execution.StreamModel(ctx, j, state, language, []tool.Tool{read}, func() string { return "local:///" }, roles.CodingRole)
	}
	done := make(chan error, 1)
	s.Model = language
	go func() {
		err := s.Execution.Execute(work, j, stream, nil)
		s.Scheduler.Release(j.Identity, cancel)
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
	if err := s.Conversations.Stop(ctx, "one", chat.ID, false, j.Turn); err != nil {
		t.Fatal(err)
	}
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatalf("the model run did not observe cancellation: %v", err)
	}
	stopped, err := s.DB.Run.Get(ctx, j.Turn)
	if err != nil || stopped.State != run.StateStopped {
		t.Fatalf("read interruption required confirmation: %v, %v", stopped, err)
	}
	turn, sequence := agenttest.ContinueTestTarget(t, s, chat)
	if turn != j.Turn || sequence == 0 {
		t.Fatalf("stopped continuation target = %s/%d", turn, sequence)
	}
	if _, err := s.Conversations.Regenerate(ctx, "one", chat.ID, turn, "", nil, nil); !errors.Is(err, chats.ErrStaleRetry) {
		t.Fatalf("stopped tool run could be regenerated: %v", err)
	}
	if err := s.Conversations.ContinueTurn(ctx, "one", chat.ID, turn, sequence, nil); err != nil {
		t.Fatal(err)
	}
	probe := &agenttest.CapturedPromptModel{}
	s.Model = probe
	resumed := agenttest.NextJob(t, s, chat.ID)
	if resumed.Turn != j.Turn {
		t.Fatalf("continue started a different turn: %s", resumed.Turn)
	}
	if err := s.Execution.Run(ctx, resumed); err != nil {
		t.Fatal(err)
	}
	if len(probe.Calls) == 0 {
		t.Fatal("the next turn never reached the model")
	}
	calls, ids, results := agenttest.RecoveredToolExchange(t, probe.Calls[0].Prompt)
	want := []string{"slow", "fast"}
	if !slices.Equal(calls, want) || !slices.Equal(ids, want) || results["slow"] != checkpoint.ToolResultLost || results["fast"] != checkpoint.ToolResultLost {
		t.Fatalf("local calls %v and results %v did not recover in order: %v", calls, ids, results)
	}
}

func TestStoppedToolRecoveryKeepsLargeExchangeAndPromptWindow(t *testing.T) {
	s := agenttest.New(t)
	ctx := t.Context()
	chat, err := s.Conversations.Create(ctx, "one", "", false)
	if err != nil {
		t.Fatal(err)
	}
	agenttest.SubmitTest(t, s, chat.ID, "previous prompt", "steer")
	j := agenttest.NextJob(t, s, chat.ID)
	state, err := s.Execution.Begin(ctx, j)
	if err != nil || state == nil {
		t.Fatalf("begin: %v", err)
	}
	if _, err := s.Execution.Receive(ctx, j, state); err != nil {
		t.Fatal(err)
	}
	call := model.ToolCallPart{ToolCallID: "oversize", ToolName: "shell", Input: `{"command":"` + strings.Repeat("x", 48<<20) + `"}`}
	state.PromptWindow = []byte(`{"Version":2,"Entries":[],"RequestSignature":"` + strings.Repeat("y", 8<<20) + `"}`)
	state.Staged = []model.Message{{Role: model.MessageRoleAssistant, Content: []model.MessagePart{call}}}
	state.Effects = map[string]bool{call.ToolCallID: true}
	if err := s.Checkpoint.Save(ctx, j, state); err != nil {
		t.Fatal(err)
	}
	if err := s.Conversations.Stop(ctx, "one", chat.ID, false, j.Turn); err != nil {
		t.Fatal(err)
	}
	current, err := s.DB.Run.Get(ctx, j.Turn)
	if err != nil {
		t.Fatal(err)
	}
	if current.State != run.StateInterrupted || current.Acknowledged {
		t.Fatalf("oversize recovery state = %s, acknowledged = %t", current.State, current.Acknowledged)
	}
	recovered, err := checkpoint.ReadRunCheckpoint(ctx, s.DB.Client, j.Conversation, current.Checkpoint)
	if err != nil {
		t.Fatal(err)
	}
	if len(recovered.Staged) != 0 || len(recovered.History) != len(state.History)+2 || !bytes.Equal(recovered.PromptWindow, state.PromptWindow) {
		t.Fatalf("incomplete recovery: %d staged, %d history, %d window bytes", len(recovered.Staged), len(recovered.History), len(recovered.PromptWindow))
	}
	calls, ids, results := agenttest.RecoveredToolExchange(t, recovered.History)
	if !slices.Equal(calls, []string{call.ToolCallID}) || !slices.Equal(ids, calls) || results[call.ToolCallID] != checkpoint.ToolOutcomeUnknown {
		t.Fatalf("lost interrupted call: %v, %v, %v", calls, ids, results)
	}
	got, ok := model.AsMessagePart[model.ToolCallPart](recovered.History[len(state.History)].Content[0])
	if !ok || got.Input != call.Input {
		t.Fatal("recovered tool arguments changed")
	}
}

func TestCloudRetiredToolStopsOnlyItsTurn(t *testing.T) {
	for _, name := range []string{"grep", "codemode"} {
		t.Run(name, func(t *testing.T) {
			s := agenttest.New(t)
			ctx := t.Context()
			chat := agenttest.OrdinaryTest(t, s)
			agenttest.SubmitTest(t, s, chat.ID, "original request", "steer")
			j := agenttest.NextJob(t, s, chat.ID)
			state := agenttest.StartedContinueFixture(t, s, j)
			state.Staged = []model.Message{{Role: model.MessageRoleAssistant, Content: []model.MessagePart{
				model.ToolCallPart{ToolName: "read", ToolCallID: "done", Input: "{}"},
				model.ToolCallPart{ToolName: name, ToolCallID: "pending", Input: "{}"},
			}}}
			state.SaveToolResult(model.ToolResultPart{ToolCallID: "done", Output: model.ToolResultOutputContentText{Text: "durable result"}})
			if name == "codemode" {
				state.Effects = map[string]bool{"prior": true}
				state.Script = []byte(`{"id":"script","journal":{"calls":[{"name":"glob","status":"queued"}]},"receipts":{"prior":{"id":"prior","name":"write","text":"saved"}}}`)
			}
			if err := s.Checkpoint.Save(ctx, j, state); err != nil {
				t.Fatal(err)
			}
			probe := &agenttest.CapturedPromptModel{}
			s.Model = probe
			if err := s.Execution.Run(ctx, j); err != nil {
				t.Fatal(err)
			}
			current, err := s.DB.Run.Get(ctx, j.Turn)
			if err != nil || current.State != run.StateStopped || len(probe.Calls) > 0 {
				t.Fatalf("retired tool recovery: %v, calls=%d, error=%v", current, len(probe.Calls), err)
			}
			if turn, _ := agenttest.ContinueTestTarget(t, s, chat); turn != "" {
				t.Fatalf("offered retired turn %q for replay", turn)
			}
			agenttest.SubmitTest(t, s, chat.ID, "new request", "steer")
			if err := s.Execution.Run(ctx, agenttest.NextJob(t, s, chat.ID)); err != nil {
				t.Fatal(err)
			}
			if len(probe.Calls) == 0 {
				t.Fatal("new request blocked")
			}
			_, _, results := agenttest.RecoveredToolExchange(t, probe.Calls[0].Prompt)
			if results["done"] != "durable result" || results["pending"] == "" {
				t.Fatal(results)
			}
		})
	}
}
