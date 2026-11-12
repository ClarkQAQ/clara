package agent

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"sync"
	"testing"
	"time"

	"clara-cloud/internal/db/query"
	"clara-code/pkg/model"
)

func seedManualContext(t *testing.T, s *Service, clara bool) (query.Conversation, []byte) {
	t.Helper()
	ctx := t.Context()
	c, err := s.Create(ctx, "one", "context", clara)
	if err != nil {
		t.Fatal(err)
	}
	history, err := json.Marshal([]model.Message{
		model.NewUserMessage("old context"),
		{Role: model.MessageRoleAssistant, Content: []model.MessagePart{model.TextPart{Text: "old answer"}}},
		model.NewUserMessage("latest context"),
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.DB.ExecContext(ctx, "UPDATE agent_contexts SET history=? WHERE owner_id=?", history, c.ID); err != nil {
		t.Fatal(err)
	}
	if err := s.DB.Q.InsertAgentIncomingMessage(ctx, query.InsertAgentIncomingMessageParams{
		ID: c.ID + ":old", ConversationID: c.ID, Role: "user", Body: "old context", CreatedAt: now(),
	}); err != nil {
		t.Fatal(err)
	}
	return c, history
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
			s := testService(t)
			t.Cleanup(s.closeContextWork)
			c, original := seedManualContext(t, s, tc.clara)
			fixture := &gatedContextSummary{entered: make(chan struct{}), release: make(chan struct{}), fail: tc.result == "failed"}
			s.Model = fixture
			request, cancel := context.WithCancel(ctx)
			defer cancel()
			done := make(chan error, 1)
			go func() { done <- s.Compress(request, "one", c.ID) }()
			select {
			case <-fixture.entered:
			case err := <-done:
				t.Fatalf("compression exited before generating: %v", err)
			case <-time.After(5 * time.Second):
				t.Fatal("compression never started")
			}
			operation, err := s.DB.Q.ActiveManualContextOperation(ctx, c.ID)
			if err != nil {
				t.Fatal(err)
			}
			if err := s.Fold(ctx, "one", c.ID); !errors.Is(err, ErrBusy) {
				t.Fatalf("accepted overlapping manual operation: %v", err)
			}
			other, err := s.Create(ctx, "two", "other", false)
			if err != nil {
				t.Fatal(err)
			}
			if err := s.StopContextOperation(ctx, "two", other.ID, operation); err != nil {
				t.Fatal(err)
			}
			first := submitTest(t, s, c.ID, "first", "steer")
			var sends sync.WaitGroup
			for range 5 {
				sends.Go(func() {
					result, err := s.Submit(ctx, "one", c.ID, SubmitInput{Text: "second", RequestID: "second", Mode: "steer"})
					if err != nil || result.Status != "queued" || result.TurnID != "" {
						t.Errorf("concurrent submission did not queue: %+v %v", result, err)
					}
				})
			}
			sends.Wait()
			queue := queueTest(t, s, c.ID)
			if first.Status != "queued" || first.TurnID != "" || len(queue.Messages) != 2 || queue.Messages[0].ID != first.MessageID {
				t.Fatalf("unexpected queue: %+v %+v", first, queue)
			}
			if _, err := s.ChangeQueue(ctx, "one", c.ID, first.MessageID, "steer", queue.Version); !errors.Is(err, ErrBusy) {
				t.Fatalf("steering during a rewrite returned %v", err)
			}
			if err := s.promoteQueues(ctx); err != nil {
				t.Fatal(err)
			}
			if got := transcript(t, s, c.ID); !slices.Equal(got, []string{"user:old context"}) {
				t.Fatalf("messages escaped the queue: %v", got)
			}

			if tc.clara {
				cancel()
			}
			if tc.result == "stopped" {
				if err := s.StopContextOperation(ctx, "one", c.ID, operation); err != nil {
					t.Fatal(err)
				}
			} else {
				close(fixture.release)
			}
			select {
			case err := <-done:
				if (err != nil) != (tc.result == "failed") {
					t.Fatalf("unexpected rewrite result: %v", err)
				}
			case <-time.After(5 * time.Second):
				t.Fatal("compression did not settle")
			}
			var status string
			var anchor, messageSequence, started, finished int64
			if err := s.DB.QueryRowContext(ctx, `SELECT o.state,o.after_message_sequence,m.sequence,o.started_at,o.finished_at
				FROM context_operations o JOIN messages m ON m.id=? WHERE o.id=?`, c.ID+":old", operation).
				Scan(&status, &anchor, &messageSequence, &started, &finished); err != nil {
				t.Fatal(err)
			}
			if status != tc.result || anchor != messageSequence || started == 0 || finished < started {
				t.Fatalf("incorrect operation: %s anchor %d/%d time %d/%d", status, anchor, messageSequence, started, finished)
			}
			contextAfter, err := s.DB.Q.AgentWorkingContext(ctx, c.ID)
			if err != nil {
				t.Fatal(err)
			}
			if changed := !slices.Equal(original, contextAfter.History); changed != (tc.result == "completed") {
				t.Fatalf("unexpected context after %s: %s", tc.result, contextAfter.History)
			}
			retry := submitTest(t, s, c.ID, "first", "steer")
			if retry.MessageID != first.MessageID {
				t.Fatalf("retry across completion lost its receipt: %+v", retry)
			}
			if tc.result != "completed" {
				queue := queueTest(t, s, c.ID)
				if !queue.Paused || len(queue.Messages) != 2 {
					t.Fatalf("queue was not preserved and paused: %+v", queue)
				}
				if _, err := s.ChangeQueue(ctx, "one", c.ID, "", "resume", queue.Version); err != nil {
					t.Fatal(err)
				}
			}
			if err := s.promoteQueues(ctx); err != nil {
				t.Fatal(err)
			}
			if got := transcript(t, s, c.ID); !slices.Equal(got, []string{"user:old context", "user:first"}) {
				t.Fatalf("queue was not promoted in order: %v", got)
			}
			if queue := queueTest(t, s, c.ID); len(queue.Messages) != 1 || queue.Messages[0].Text != "second" {
				t.Fatalf("unexpected remaining queue: %+v", queue)
			}
		})
	}
}

func TestManualContextOperationDefersClaraChannel(t *testing.T) {
	ctx := t.Context()
	s := testService(t)
	t.Cleanup(s.closeContextWork)
	c, _ := seedManualContext(t, s, true)
	credential := []byte("credential")
	if _, err := s.DB.ExecContext(ctx, `INSERT INTO channel_bindings(id,account_id,platform,peer,credential,credential_hash,enabled)
		VALUES('binding','one','telegram','peer',?,'hash',1)`, credential); err != nil {
		t.Fatal(err)
	}
	fixture := &gatedContextSummary{entered: make(chan struct{}), release: make(chan struct{})}
	s.Model = fixture
	done := make(chan error, 1)
	go func() { done <- s.Compress(ctx, "one", c.ID) }()
	select {
	case <-fixture.entered:
	case err := <-done:
		t.Fatalf("compression exited before generating: %v", err)
	case <-time.After(5 * time.Second):
		t.Fatal("compression never started")
	}
	turn, err := s.SendChannel(ctx, "one", c.ID, "channel input", "channel-id", "binding", "reply", credential, nil)
	if err != nil || turn != "" {
		t.Fatalf("channel input started a run during compression: %q %v", turn, err)
	}
	if err := s.Clara.promoteEvents(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := s.DB.Q.AgentActiveRun(ctx, c.ID); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("channel event promoted during compression: %v", err)
	}
	close(fixture.release)
	finishedRun(t, done)
	if err := s.Clara.promoteEvents(ctx); err != nil {
		t.Fatal(err)
	}
	job := nextJob(t, s, c.ID)
	rows, err := s.DB.Q.AgentPendingRunInputs(ctx, query.AgentPendingRunInputsParams{RunID: job.turn})
	if err != nil || len(rows) != 1 || rows[0].Body != "channel input" || rows[0].ChannelID != "binding" {
		t.Fatalf("deferred channel did not reach the next run: %+v %v", rows, err)
	}
	turn, err = s.SendChannel(ctx, "one", c.ID, "channel input", "channel-id", "binding", "reply", credential, nil)
	if err != nil || turn != job.turn {
		t.Fatalf("channel retry lost its original run: %q %v", turn, err)
	}
}

func TestRecoverManualContextOperation(t *testing.T) {
	ctx := t.Context()
	s := testService(t)
	c, original := seedManualContext(t, s, false)
	if err := s.DB.Transaction(ctx, func(tx *sql.Tx) error {
		return insertContextOperation(ctx, tx, c.ID, "", "orphaned", "compress")
	}); err != nil {
		t.Fatal(err)
	}
	submitTest(t, s, c.ID, "after restart", "queue")
	restarted := New(s.DB, s.Blobs, nil, Demo{}, 2, s.Log)
	if err := restarted.RecoverContextOperations(ctx); err != nil {
		t.Fatal(err)
	}
	if err := restarted.RecoverContextOperations(ctx); err != nil {
		t.Fatal(err)
	}
	var state string
	if err := s.DB.QueryRowContext(ctx, "SELECT state FROM context_operations WHERE id='orphaned'").Scan(&state); err != nil || state != "interrupted" {
		t.Fatalf("orphan operation has state %q: %v", state, err)
	}
	queue := queueTest(t, s, c.ID)
	if !queue.Paused || len(queue.Messages) != 1 {
		t.Fatalf("restart changed the queued input: %+v", queue)
	}
	working, err := s.DB.Q.AgentWorkingContext(ctx, c.ID)
	if err != nil || !slices.Equal(original, working.History) {
		t.Fatalf("restart changed context: %s %v", working.History, err)
	}
}
