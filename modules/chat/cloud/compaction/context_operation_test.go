package compaction_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	ent "clara/ent/cloud"
	"clara/ent/cloud/contextoperation"
	"clara/internal/selected/agent/cloud"
	"clara/internal/selected/agent/cloud/agenttest"
	"clara/internal/selected/agent/cloud/demo"
	"clara/internal/selected/agent/cloud/execution"
	"clara/internal/selected/channels/cloud/wire"
	chats "clara/internal/selected/chat/cloud"
	"clara/internal/selected/chat/cloud/checkpoint"
	"clara/internal/selected/chat/cloud/compaction"
	runevents "clara/internal/selected/chat/cloud/events"
	chatlog "clara/internal/selected/chat/cloud/history"
	"clara/internal/selected/chat/cloud/host"
	"clara/internal/selected/chat/cloud/prompting"
	"clara/internal/selected/models/cloud"
	"clara/pkg/core/prompt"
	"clara/pkg/model"
)

func TestManualCompactionReplaysHistoricalContext(t *testing.T) {
	s := agenttest.New(t)
	chat, _ := agenttest.SeedManualContext(t, s, false)
	row, err := s.DB.Message.Query().Only(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	header := chatlog.MessageHeader{ID: row.Key, Channel: "web", Event: "user"}
	history := []model.Message{
		model.NewUserMessage(header.Prepend("old context")),
		{Role: model.MessageRoleAssistant, Content: []model.MessagePart{model.TextPart{Text: "final answer"}}},
	}
	_, window, err := (prompt.Window{}).Prepare(history[:1], []prompt.Fragment{
		prompting.RequestContext("plan", "agent runtime", "", "current checklist"),
		prompting.RequestContext(checkpoint.MemoryFragmentKind, "account", "", "private memory"),
		prompting.LiveFragment(prompting.RequestContext("workspace_instructions", "workspace", "", "live rules")),
	})
	if err != nil {
		t.Fatal(err)
	}
	var summary string
	s.Model = agenttest.MediaCompactionModel{Capture: func(call model.Call) {
		summary = agenttest.PromptHistoryJSON(t, call.Prompt)
	}}
	compacted, next, err := s.Context.CompactWindow(t.Context(), chat, "", history, window)
	if err != nil || !next.Matches(compacted) {
		t.Fatalf("manual compaction failed to remap its window: %v", err)
	}
	agenttest.RequirePromptText(t, summary, "current checklist", chatlog.MessageReference(row), "old context", "final answer")
	for _, omitted := range []string{"private memory", "live rules", row.Key} {
		if strings.Contains(summary, omitted) {
			t.Fatalf("summary included %q", omitted)
		}
	}
}

func TestManualClaraCompressionUsesRelayOutputLimit(t *testing.T) {
	for _, tc := range []struct {
		name, protocol string
		maxOutput      int64
	}{
		{name: "Responses default", protocol: "responses"},
		{name: "Responses configured limit", protocol: "responses", maxOutput: 8192},
		{name: "Completions default", protocol: "completions"},
		{name: "Completions configured limit", protocol: "completions", maxOutput: 8192},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			s := agenttest.New(t)
			c, _ := agenttest.SeedManualContext(t, s, true)
			const summary = "The earlier task is complete. The latest task remains open."
			instruction, _, _ := strings.Cut(prompt.Default("compact"), "\n")
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var input map[string]json.RawMessage
				if err := json.NewDecoder(r.Body).Decode(&input); err != nil {
					t.Error(err)
					w.WriteHeader(http.StatusBadRequest)
					return
				}
				limitKey, promptKey := "max_output_tokens", "input"
				if tc.protocol == "completions" {
					limitKey, promptKey = "max_tokens", "messages"
				}
				limit, present := input[limitKey]
				if tc.maxOutput == 0 {
					if present {
						t.Errorf("%s = %s, want field omitted", limitKey, limit)
					}
				} else if string(limit) != strconv.FormatInt(tc.maxOutput, 10) {
					t.Errorf("%s = %q, want %d", limitKey, limit, tc.maxOutput)
				}
				request := string(input[promptKey])
				if strings.Count(request, "summary-all") != 1 || strings.Contains(request, "summary-agent") {
					t.Error("manual summary must include only the all-requests model prompt")
				}
				if !strings.Contains(request, "old answer") || !strings.Contains(request, instruction) {
					t.Errorf("summary omitted native history or instructions: %s", request)
				}
				if tc.protocol == "responses" {
					w.Header().Set("Content-Type", "application/json")
					fmt.Fprintf(w, `{"id":"resp_compact","object":"response","model":"fixture","status":"completed","output":[{"id":"msg_summary","type":"message","role":"assistant","status":"completed","content":[{"type":"output_text","text":%q,"annotations":[]}]}],"usage":{"input_tokens":8,"output_tokens":10,"total_tokens":18}}`, summary)
				} else {
					w.Header().Set("Content-Type", "text/event-stream")
					fmt.Fprintf(w, "data: "+`{"id":"cmpl_compact","model":"fixture","choices":[{"index":0,"delta":{"role":"assistant","content":%q},"finish_reason":null}]}`+"\n\n", summary)
					fmt.Fprint(w, "data: "+`{"id":"cmpl_compact","model":"fixture","choices":[{"index":0,"delta":{},"finish_reason":"stop"}],"usage":{"prompt_tokens":8,"completion_tokens":10,"total_tokens":18}}`+"\n\ndata: [DONE]\n\n")
				}
			}))
			t.Cleanup(upstream.Close)
			agenttest.UseTestModelRelayWithModel(t, s, upstream.URL, tc.protocol, relay.Model{
				MaxOutput: tc.maxOutput, AllRequestsPrompt: "summary-all", AgentPrompt: "summary-agent",
			})
			if err := s.Context.Compress(ctx, "one", c.ID); err != nil {
				t.Fatal(err)
			}
			saved, err := chatlog.WorkingContext(ctx, s.DB.Client, c.ID)
			if err != nil {
				t.Fatal(err)
			}
			agenttest.RequirePromptText(t, string(saved.History), `"kind":"handoff"`, summary, "latest context")
		})
	}
}

func TestManualContextOperationQueue(t *testing.T) {
	for _, tc := range []struct {
		name, result string
		clara        bool
	}{
		{name: "ordinary", result: "completed"},
		{name: "Clara after request disconnect", result: "completed", clara: true},
		{name: "failed", result: "failed"},
		{name: "stopped", result: "stopped"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			s := agenttest.New(t)
			t.Cleanup(s.Context.CloseContextWork)
			c, original := agenttest.SeedManualContext(t, s, tc.clara)
			fixture := &agenttest.GatedContextSummary{Entered: make(chan struct{}), Release: make(chan struct{}), Fail: tc.result == "failed"}
			s.Model = fixture
			request, cancel := context.WithCancel(ctx)
			defer cancel()
			done := make(chan error, 1)
			go func() { done <- s.Context.Compress(request, "one", c.ID) }()
			select {
			case <-fixture.Entered:
			case err := <-done:
				t.Fatalf("compression exited before generating: %v", err)
			case <-time.After(5 * time.Second):
				t.Fatal("compression never started")
			}
			operation, err := s.DB.ContextOperation.Query().Where(runevents.ManualContextOperation(c.ID)...).Only(ctx)
			if err != nil {
				t.Fatal(err)
			}
			if err := s.Context.Fold(ctx, "one", c.ID); !errors.Is(err, host.ErrBusy) {
				t.Fatalf("accepted overlapping manual operation: %v", err)
			}
			other, err := s.Conversations.Create(ctx, "two", "other", false)
			if err != nil {
				t.Fatal(err)
			}
			if err := s.Context.Stop(ctx, "two", other.ID, operation.Key); err != nil {
				t.Fatal(err)
			}
			first := agenttest.SubmitTest(t, s, c.ID, "first", "steer")
			var sends sync.WaitGroup
			for range 5 {
				sends.Go(func() {
					result, err := s.Conversations.Submit(ctx, "one", c.ID, chats.SubmitInput{Text: "second", RequestID: "second", Mode: "steer"})
					if err != nil || result.Status != "queued" || result.TurnID != "" {
						t.Errorf("concurrent submission did not queue: %+v %v", result, err)
					}
				})
			}
			sends.Wait()
			queue := agenttest.QueueTest(t, s, c.ID)
			if first.Status != "queued" || first.TurnID != "" || len(queue.Messages) != 2 || queue.Messages[0].ID != first.MessageID {
				t.Fatalf("unexpected queue: %+v %+v", first, queue)
			}
			if _, err := s.Conversations.ChangeQueue(ctx, "one", c.ID, first.MessageID, "steer", queue.Version); !errors.Is(err, host.ErrBusy) {
				t.Fatalf("steering during a rewrite returned %v", err)
			}
			if err := s.Conversations.PromoteQueues(ctx); err != nil {
				t.Fatal(err)
			}
			if got := agenttest.Transcript(t, s, c.ID); !slices.Equal(got, []string{"user:old context"}) {
				t.Fatalf("messages escaped the queue: %v", got)
			}

			if tc.clara {
				cancel()
			}
			if tc.result == "stopped" {
				if err := s.Context.Stop(ctx, "one", c.ID, operation.Key); err != nil {
					t.Fatal(err)
				}
			} else {
				close(fixture.Release)
			}
			select {
			case err := <-done:
				if (err != nil) != (tc.result == "failed") {
					t.Fatalf("unexpected rewrite result: %v", err)
				}
			case <-time.After(5 * time.Second):
				t.Fatal("compression did not settle")
			}
			result, err := s.DB.ContextOperation.Get(ctx, operation.ID)
			if err != nil {
				t.Fatal(err)
			}
			old, err := chatlog.ReplyMessage(ctx, s.DB.Client, c.ID, c.ID+":old")
			if err != nil {
				t.Fatal(err)
			}
			if string(result.State) != tc.result || result.AfterMessageSequence != old.ID || result.StartedAt == 0 || result.FinishedAt < result.StartedAt {
				t.Fatalf("incorrect operation: %v, message sequence %d", result, old.ID)
			}
			contextAfter, err := chatlog.WorkingContext(ctx, s.DB.Client, c.ID)
			if err != nil {
				t.Fatal(err)
			}
			if changed := !slices.Equal(original, contextAfter.History); changed != (tc.result == "completed") {
				t.Fatalf("unexpected context after %s: %s", tc.result, contextAfter.History)
			}
			retry := agenttest.SubmitTest(t, s, c.ID, "first", "steer")
			if retry.MessageID != first.MessageID {
				t.Fatalf("retry across completion lost its receipt: %+v", retry)
			}
			if tc.result != "completed" {
				queue := agenttest.QueueTest(t, s, c.ID)
				if !queue.Paused || len(queue.Messages) != 2 {
					t.Fatalf("queue was not preserved and paused: %+v", queue)
				}
				if _, err := s.Conversations.ChangeQueue(ctx, "one", c.ID, "", "resume", queue.Version); err != nil {
					t.Fatal(err)
				}
			}
			if err := s.Conversations.PromoteQueues(ctx); err != nil {
				t.Fatal(err)
			}
			j := agenttest.NextJob(t, s, c.ID)
			state, err := s.Execution.Begin(ctx, j)
			if err != nil {
				t.Fatal(err)
			}
			if _, err = s.Execution.Receive(ctx, j, state); err != nil {
				t.Fatal(err)
			}
			if got := agenttest.Transcript(t, s, c.ID); !slices.Equal(got, []string{"user:old context", "user:first", "user:second"}) {
				t.Fatalf("queue was not promoted in order: %v", got)
			}
			if queue := agenttest.QueueTest(t, s, c.ID); len(queue.Messages) != 0 {
				t.Fatalf("unexpected remaining queue: %+v", queue)
			}
		})
	}
}

func TestManualContextOperationDefersClaraChannel(t *testing.T) {
	ctx := t.Context()
	s := agenttest.New(t)
	t.Cleanup(s.Context.CloseContextWork)
	c, _ := agenttest.SeedManualContext(t, s, true)
	files := []chatlog.MessageAttachment{{Path: "/channel-input.txt", Name: "channel-input.txt"}}
	if err := s.Blobs.Write(ctx, "one", files[0].Path, []byte("channel attachment"), 0600, true, false); err != nil {
		t.Fatal(err)
	}
	credential := []byte("credential")
	if err := s.DB.ChannelBinding.Create().SetID("binding").SetAccountID("one").SetPlatform("telegram").SetPeer("peer").
		SetCredential(credential).SetCredentialHash("hash").SetEnabled(true).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	fixture := &agenttest.GatedContextSummary{Entered: make(chan struct{}), Release: make(chan struct{})}
	s.Model = fixture
	done := make(chan error, 1)
	go func() { done <- s.Context.Compress(ctx, "one", c.ID) }()
	select {
	case <-fixture.Entered:
	case err := <-done:
		t.Fatalf("compression exited before generating: %v", err)
	case <-time.After(5 * time.Second):
		t.Fatal("compression never started")
	}
	source := wire.InboundSource{Platform: "telegram", Chat: wire.ChatGroup, SenderKind: wire.SenderUser, SenderID: "10", SenderName: "Alice"}
	turn, err := s.Conversations.SendChannel(ctx, "one", c.ID, "channel input", "channel-id", "binding", "reply", credential, files, &source, nil)
	if err != nil || turn != "" {
		t.Fatalf("channel input started a run during compression: %q %v", turn, err)
	}
	if err := s.Conversations.PromoteEvents(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := runevents.ActiveRunID(ctx, s.DB.Client, c.ID); !ent.IsNotFound(err) {
		t.Fatalf("channel event promoted during compression: %v", err)
	}
	close(fixture.Release)
	agenttest.FinishedRun(t, done)
	if err := s.Conversations.PromoteEvents(ctx); err != nil {
		t.Fatal(err)
	}
	job := agenttest.NextJob(t, s, c.ID)
	rows, err := execution.PendingRunInputs(ctx, s.DB.Client, job, "")
	if err != nil || len(rows) != 1 || rows[0].Body != "channel input" || rows[0].ChannelID != "binding" {
		t.Fatalf("deferred channel did not reach the next run: %+v %v", rows, err)
	}
	if rows[0].ChannelSource == nil || *rows[0].ChannelSource != source {
		t.Fatalf("deferred channel lost its sender: %+v", rows[0].ChannelSource)
	}
	renamed := source
	renamed.SenderName = "Alice Chen"
	turn, err = s.Conversations.SendChannel(ctx, "one", c.ID, "channel input", "channel-id", "binding", "reply", credential, files, &renamed, nil)
	if err != nil || turn != job.Turn {
		t.Fatalf("channel retry lost its original run: %q %v", turn, err)
	}
	batch, err := s.DB.Message.Query().Where(chatlog.MessageBatchRows(rows[0].MessageKey)).All(ctx)
	if err != nil || len(batch) != 2 {
		t.Fatalf("channel batch: %+v %v", batch, err)
	}
	for _, item := range batch {
		if item.ChannelSource == nil || *item.ChannelSource != source {
			t.Fatalf("channel retry or file lost the original sender: %+v", item.ChannelSource)
		}
	}
	files[0].Name = "different.txt"
	if _, err := s.Conversations.SendChannel(ctx, "one", c.ID, "channel input", "channel-id", "binding", "reply", credential, files, nil, nil); !errors.Is(err, host.ErrInvalid) {
		t.Fatalf("channel retry accepted a changed attachment: %v", err)
	}
	state, err := s.Execution.Begin(ctx, job)
	if err != nil {
		t.Fatal(err)
	}
	input, err := s.Execution.Receive(ctx, job, state)
	if err != nil || len(input) != 1 {
		t.Fatalf("receive channel inputs: %+v %v", input, err)
	}
	part, _ := model.AsMessagePart[model.TextPart](input[0].Content[0])
	header, _, parsed := chatlog.ParseMessageHeader(part.Text)
	if !parsed || header.Channel != "binding" || header.Event != "channel" || header.Source == nil || *header.Source != source {
		t.Fatalf("model input lost the channel sender: %q", part.Text)
	}
}

func TestRecoverManualContextOperation(t *testing.T) {
	ctx := t.Context()
	s := agenttest.New(t)
	c, original := agenttest.SeedManualContext(t, s, false)
	if err := s.DB.Write(ctx, func(tx *ent.Tx) error {
		return compaction.InsertContextOperation(ctx, s.DB, tx, c.ID, "", "orphaned", "compress")
	}); err != nil {
		t.Fatal(err)
	}
	agenttest.SubmitTest(t, s, c.ID, "after restart", "queue")
	restarted := agent.New(s.DB, s.Blobs, nil, demo.Fixture{}, 2, s.Log)
	if err := restarted.Context.Recover(ctx); err != nil {
		t.Fatal(err)
	}
	if err := restarted.Context.Recover(ctx); err != nil {
		t.Fatal(err)
	}
	result, err := s.DB.ContextOperation.Query().Where(contextoperation.KeyEQ("orphaned")).Only(ctx)
	if err != nil || result.State != contextoperation.StateInterrupted {
		t.Fatalf("orphan operation state: %v %v", result, err)
	}
	queue := agenttest.QueueTest(t, s, c.ID)
	if !queue.Paused || len(queue.Messages) != 1 {
		t.Fatalf("restart changed the queued input: %+v", queue)
	}
	working, err := chatlog.WorkingContext(ctx, s.DB.Client, c.ID)
	if err != nil || !slices.Equal(original, working.History) {
		t.Fatalf("restart changed context: %s %v", working.History, err)
	}
}
