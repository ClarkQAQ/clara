package agent

import (
	"context"
	"database/sql"
	"errors"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"clara-cloud/internal/blob"
	"clara-cloud/internal/config"
	"clara-cloud/internal/db"
	"clara-code/pkg/model"
)

func submitTest(t *testing.T, s *Service, conversation, text, mode string) SubmissionResult {
	t.Helper()
	result, err := s.Submit(context.Background(), "one", conversation, SubmitInput{Text: text, Mode: mode, RequestID: text})
	if err != nil {
		t.Fatal(err)
	}
	return result
}
func queueTest(t *testing.T, s *Service, c string) Queue {
	t.Helper()
	q, err := s.MessageQueue(context.Background(), "one", c)
	if err != nil {
		t.Fatal(err)
	}
	return q
}
func nextJob(t *testing.T, s *Service, c string) job {
	t.Helper()
	var j job
	err := s.DB.QueryRowContext(context.Background(), `SELECT t.id,c.id,c.account_id,c.title,c.kind,c.cwd,t.model_alias,t.reasoning_effort,t.plan_mode FROM runs t JOIN conversations c ON c.id=t.conversation_id WHERE c.id=? AND t.state IN ('queued','running')`, c).
		Scan(&j.turn, &j.conversation, &j.account, &j.title, &j.kind, &j.cwd, &j.modelAlias, &j.effort, &j.plan)
	if err != nil {
		t.Fatal(err)
	}
	return j
}
func transcript(t *testing.T, s *Service, c string) []string {
	t.Helper()
	rows, err := s.DB.QueryContext(context.Background(), "SELECT role||':'||body FROM messages WHERE conversation_id=? ORDER BY sequence", c)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var result []string
	for rows.Next() {
		var body string
		if err := rows.Scan(&body); err != nil {
			t.Fatal(err)
		}
		result = append(result, body)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return result
}

type gatedModel struct {
	Demo
	mu      sync.Mutex
	calls   int
	entered chan struct{}
	release chan struct{}
}

func (g *gatedModel) Stream(ctx context.Context, call model.Call) (model.StreamResponse, error) {
	g.mu.Lock()
	g.calls++
	first := g.calls == 1
	g.mu.Unlock()
	stream, err := g.Demo.Stream(ctx, call)
	if err != nil || !first {
		return stream, err
	}
	return func(yield func(model.StreamPart) bool) {
		waiting := true
		stream(func(part model.StreamPart) bool {
			if !yield(part) {
				return false
			}
			if waiting && part.Type == model.StreamPartTypeTextDelta {
				waiting = false
				close(g.entered)
				select {
				case <-g.release:
				case <-ctx.Done():
					return false
				}
			}
			return true
		})
	}, nil
}
func gatedRun(t *testing.T, s *Service, c string) (*gatedModel, <-chan error) {
	t.Helper()
	gate := &gatedModel{entered: make(chan struct{}), release: make(chan struct{})}
	s.Model = gate
	done := make(chan error, 1)
	j := nextJob(t, s, c)
	go func() { done <- s.run(context.Background(), j) }()
	select {
	case <-gate.entered:
	case <-time.After(5 * time.Second):
		t.Fatal("model did not enter stream")
	}
	return gate, done
}
func finishedRun(t *testing.T, done <-chan error) {
	t.Helper()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("run did not finish")
	}
}

func TestSteeringAtSafeBoundaryAndFinalBoundary(t *testing.T) {
	for _, toolStep := range []bool{true, false} {
		t.Run(map[bool]string{true: "next model step", false: "final answer race"}[toolStep], func(t *testing.T) {
			s := testService(t)
			ctx := context.Background()
			c, err := s.Create(ctx, "one", "", false)
			if err != nil {
				t.Fatal(err)
			}
			text := "first"
			if toolStep {
				text = "TOOL_TEST"
			}
			first := submitTest(t, s, c.ID, text, "steer")
			gate, done := gatedRun(t, s, c.ID)
			guide := submitTest(t, s, c.ID, "new instruction", "steer")
			if guide.TurnID != first.TurnID || len(transcript(t, s, c.ID)) != 2 {
				t.Fatal("guide was not immediately added to active transcript")
			}
			close(gate.release)
			finishedRun(t, done)
			q := queueTest(t, s, c.ID)
			if toolStep {
				if len(q.Messages) != 0 {
					t.Fatal("safe-boundary guide was not consumed")
				}
				got := transcript(t, s, c.ID)
				if len(got) != 3 || got[2] != "assistant:Clara 演示回复：new instruction" {
					t.Fatalf("unexpected steered transcript: %v", got)
				}
				var raw []byte
				if err := s.DB.QueryRowContext(ctx, "SELECT checkpoint FROM runs WHERE id=?", first.TurnID).Scan(&raw); err != nil {
					t.Fatal(err)
				}
				if !strings.Contains(string(raw), `"kind":"steering"`) {
					t.Fatalf("steering metadata missing: %s", raw)
				}
			} else {
				if len(q.Messages) != 1 || q.Messages[0].ID != guide.MessageID {
					t.Fatalf("late input lost: %+v", q)
				}
				got := transcript(t, s, c.ID)
				if len(got) != 3 || got[2] != "assistant:Clara 演示回复：first" {
					t.Fatalf("first answer overwritten: %v", got)
				}
				if err := s.promoteQueues(ctx); err != nil {
					t.Fatal(err)
				}
				if err := s.run(ctx, nextJob(t, s, c.ID)); err != nil {
					t.Fatal(err)
				}
				got = transcript(t, s, c.ID)
				if len(got) != 4 || got[3] != "assistant:Clara 演示回复：new instruction" {
					t.Fatalf("follow-up lost or duplicated: %v", got)
				}
			}
		})
	}
}

func TestQueueFIFOAndIndependentReplies(t *testing.T) {
	s := testService(t)
	ctx := context.Background()
	c, _ := s.Create(ctx, "one", "", false)
	submitTest(t, s, c.ID, "one", "steer")
	submitTest(t, s, c.ID, "two", "queue")
	submitTest(t, s, c.ID, "three", "queue")
	if len(transcript(t, s, c.ID)) != 1 {
		t.Fatal("queued content leaked into transcript")
	}
	if err := s.run(ctx, nextJob(t, s, c.ID)); err != nil {
		t.Fatal(err)
	}
	// A send during the idle handoff must not overtake the earlier queue.
	submitTest(t, s, c.ID, "four", "queue")
	for range 3 {
		if err := s.promoteQueues(ctx); err != nil {
			t.Fatal(err)
		}
		if err := s.run(ctx, nextJob(t, s, c.ID)); err != nil {
			t.Fatal(err)
		}
	}
	want := []string{"user:one", "assistant:Clara 演示回复：one", "user:two", "assistant:Clara 演示回复：two", "user:three", "assistant:Clara 演示回复：three", "user:four", "assistant:Clara 演示回复：four"}
	if got := transcript(t, s, c.ID); !reflect.DeepEqual(got, want) {
		t.Fatalf("transcript %v", got)
	}
	if len(queueTest(t, s, c.ID).Messages) != 0 {
		t.Fatal("queue not drained")
	}
}

func TestQueueStopConfirmAndIdempotency(t *testing.T) {
	for _, action := range []string{"keep", "clear"} {
		t.Run(action, func(t *testing.T) {
			s := testService(t)
			ctx := context.Background()
			c, _ := s.Create(ctx, "one", "", false)
			first := submitTest(t, s, c.ID, "first", "steer")
			j := nextJob(t, s, c.ID)
			state, err := s.begin(ctx, j)
			if err != nil {
				t.Fatal(err)
			}
			if _, err = s.receive(ctx, j, state); err != nil {
				t.Fatal(err)
			}
			submitTest(t, s, c.ID, "queued", "queue")
			submitTest(t, s, c.ID, "unread guide", "steer")
			if err := s.Stop(ctx, "one", c.ID, false, first.TurnID); err != nil {
				t.Fatal(err)
			}
			q := queueTest(t, s, c.ID)
			if !q.Paused || len(q.Messages) != 2 {
				t.Fatalf("pending inputs lost on stop: %+v", q)
			}
			if err := s.promoteQueues(ctx); err != nil {
				t.Fatal(err)
			}
			var active int
			s.DB.QueryRowContext(ctx, "SELECT count(*) FROM runs WHERE conversation_id=? AND state IN ('queued','running')", c.ID).Scan(&active)
			if active != 0 {
				t.Fatal("stopped queue restarted")
			}
			in := SubmitInput{Text: "replacement", RequestID: "stable", Mode: "steer"}
			if _, err := s.Submit(ctx, "one", c.ID, in); !errors.Is(err, ErrQueuePaused) {
				t.Fatalf("missing confirmation accepted: %v", err)
			}
			in.QueueAction = action
			in.QueueVersion = q.Version - 1
			if _, err := s.Submit(ctx, "one", c.ID, in); !errors.Is(err, ErrQueueChanged) {
				t.Fatalf("stale confirmation accepted: %v", err)
			}
			in.QueueVersion = q.Version
			result, err := s.Submit(ctx, "one", c.ID, in)
			if err != nil {
				t.Fatal(err)
			}
			again, err := s.Submit(ctx, "one", c.ID, in)
			if err != nil || result != again {
				t.Fatalf("retry not idempotent: %+v %v", again, err)
			}
			in.Mode = "queue"
			in.QueueAction = ""
			if _, err := s.Submit(ctx, "one", c.ID, in); !errors.Is(err, ErrInvalid) {
				t.Fatalf("changed retry accepted: %v", err)
			}
			q = queueTest(t, s, c.ID)
			if q.Paused || (action == "clear" && len(q.Messages) != 0) || (action == "keep" && len(q.Messages) != 2) {
				t.Fatalf("confirmation result: %+v", q)
			}
			if err := s.Stop(ctx, "one", c.ID, false, first.TurnID); err != nil {
				t.Fatal(err)
			}
			if nextJob(t, s, c.ID).turn != result.TurnID {
				t.Fatal("stale stop killed next turn")
			}
		})
	}
}

func TestQueueWithdrawPayloadAndMutationRace(t *testing.T) {
	s := testService(t)
	ctx := context.Background()
	c, _ := s.Create(ctx, "one", "", false)
	first := submitTest(t, s, c.ID, "first", "steer")
	draft := "edit me"
	if err := s.Blobs.Write(ctx, "one", "/queued.txt", []byte("attachment"), 0600, true, false); err != nil {
		t.Fatal(err)
	}
	in := SubmitInput{Text: "skill instruction\n\nedit me", Draft: &draft, Skills: []ComposerSkill{{Name: "Testing", Path: "/.agents/skills/testing/SKILL.md"}}, Mode: "queue", RequestID: "edit", ReplyTo: first.MessageID, Paths: []string{"/queued.txt"}}
	queued, err := s.Submit(ctx, "one", c.ID, in)
	if err != nil {
		t.Fatal(err)
	}
	q := queueTest(t, s, c.ID)
	if _, err := s.ChangeQueue(ctx, "two", c.ID, queued.MessageID, "withdraw", q.Version); err == nil {
		t.Fatal("foreign withdrawal accepted")
	}
	result, err := s.ChangeQueue(ctx, "one", c.ID, queued.MessageID, "withdraw", q.Version, "withdraw-once")
	if err != nil {
		t.Fatal(err)
	}
	if result.Withdrawn == nil || result.Withdrawn.Draft != draft || !reflect.DeepEqual(result.Withdrawn.Skills, in.Skills) || result.Withdrawn.ReplyTo != first.MessageID || len(result.Withdrawn.Attachments) != 1 || result.Withdrawn.Attachments[0].Path != "/queued.txt" {
		t.Fatalf("payload not restored: %+v", result.Withdrawn)
	}
	retried, err := s.ChangeQueue(ctx, "one", c.ID, queued.MessageID, "withdraw", q.Version, "withdraw-once")
	if err != nil || !reflect.DeepEqual(retried.Withdrawn, result.Withdrawn) {
		t.Fatalf("withdraw retry lost draft: %+v %v", retried, err)
	}
	// Two concurrent mutations may not both claim the same pending input.
	queued = submitTest(t, s, c.ID, "race", "queue")
	q = queueTest(t, s, c.ID)
	var wg sync.WaitGroup
	errs := make(chan error, 2)
	for _, action := range []string{"steer", "remove"} {
		wg.Go(func() { _, err := s.ChangeQueue(ctx, "one", c.ID, queued.MessageID, action, q.Version); errs <- err })
	}
	wg.Wait()
	close(errs)
	success, conflict := 0, 0
	for err := range errs {
		if err == nil {
			success++
		} else if errors.Is(err, ErrQueueChanged) {
			conflict++
		} else {
			t.Fatal(err)
		}
	}
	if success != 1 || conflict != 1 {
		t.Fatalf("mutation race: %d/%d", success, conflict)
	}
}

func TestQuestionAnswerUsesOrdinaryQueueAndPreservesQuote(t *testing.T) {
	s := testService(t)
	ctx := t.Context()
	c := ordinaryTest(t, s)
	first := submitTest(t, s, c.ID, "最初的问题", "steer")
	queued := submitTest(t, s, c.ID, "已经在队列中的消息", "queue")
	if err := s.Stop(ctx, "one", c.ID, false, first.TurnID); err != nil {
		t.Fatal(err)
	}
	const quote = "你选什么颜色？"
	const answer = "  蓝色\n浅一点  "
	writeAnswer := func(tx *sql.Tx) error {
		return s.submitQuestionAnswer(ctx, tx, "one", c.ID, answer, quote)
	}
	rollback := errors.New("test rollback")
	if err := s.DB.Transaction(ctx, func(tx *sql.Tx) error {
		if err := writeAnswer(tx); err != nil {
			return err
		}
		return rollback
	}); !errors.Is(err, rollback) {
		t.Fatalf("could not roll back answer: %v", err)
	}
	if got := queueTest(t, s, c.ID); !got.Paused || len(got.Messages) != 2 {
		t.Fatalf("rolled-back answer changed queue: %+v", got)
	}
	if err := s.DB.Transaction(ctx, writeAnswer); err != nil {
		t.Fatal(err)
	}
	q := queueTest(t, s, c.ID)
	if !q.Paused || len(q.Messages) != 3 || q.Messages[1].ID != queued.MessageID {
		t.Fatalf("answer modified paused queue: %+v", q)
	}
	item := q.Messages[2]
	if item.Role != "user" || item.Text != answer || item.QuestionQuote != quote {
		t.Fatalf("queued answer lost text or quote: %+v", item)
	}
	withdrawn, err := s.ChangeQueue(ctx, "one", c.ID, item.ID, "withdraw", q.Version)
	if err != nil || withdrawn.Withdrawn == nil || withdrawn.Withdrawn.QuestionQuote != quote {
		t.Fatalf("withdrawn answer lost quote: %+v %v", withdrawn, err)
	}
	other := ordinaryTest(t, s)
	resend := SubmitInput{Text: "改成绿色", Mode: "queue", WithdrawnMessageID: item.ID}
	if _, err := s.Submit(ctx, "one", other.ID, resend); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("withdrawn reference escaped its conversation: %v", err)
	}
	replacement, err := s.Submit(ctx, "one", c.ID, resend)
	if err != nil {
		t.Fatal(err)
	}
	q = queueTest(t, s, c.ID)
	if _, err := s.ChangeQueue(ctx, "one", c.ID, replacement.MessageID, "steer", q.Version); err != nil {
		t.Fatal(err)
	}
	j := nextJob(t, s, c.ID)
	state, err := s.begin(ctx, j)
	if err != nil {
		t.Fatal(err)
	}
	input, err := s.receive(ctx, j, state)
	if err != nil || len(input) != 1 || input[0].Role != model.MessageRoleUser {
		t.Fatalf("answer did not arrive as a user message: %+v %v", input, err)
	}
	part, ok := model.AsMessagePart[model.TextPart](input[0].Content[0])
	if !ok || !strings.HasSuffix(part.Text, "Answering the following question(s):\n"+quote+"\n\n"+resend.Text) {
		t.Fatalf("ordinary user message lost question context: %+v", part)
	}
	if err := s.finish(ctx, j, state, "completed", ""); err != nil {
		t.Fatal(err)
	}
	branch, err := s.Branch(ctx, "one", c.ID, "答复分支", "")
	if err != nil {
		t.Fatal(err)
	}
	var copied string
	if err := s.DB.QueryRowContext(ctx, "SELECT question_quote FROM messages WHERE conversation_id=? AND id=?", branch.ID, branch.ID+":"+replacement.MessageID).Scan(&copied); err != nil || copied != quote {
		t.Fatalf("branched message lost question quote: %q %v", copied, err)
	}
}

func TestQueueReopensFromDatabase(t *testing.T) {
	s := testService(t)
	ctx := context.Background()
	c, _ := s.Create(ctx, "one", "", false)
	submitTest(t, s, c.ID, "first", "steer")
	j := nextJob(t, s, c.ID)
	state, _ := s.begin(ctx, j)
	if _, err := s.receive(ctx, j, state); err != nil {
		t.Fatal(err)
	}
	submitTest(t, s, c.ID, "survives restart", "queue")
	if err := s.Stop(ctx, "one", c.ID, false); err != nil {
		t.Fatal(err)
	}
	var databasePath string
	if err := s.DB.QueryRowContext(ctx, "SELECT file FROM pragma_database_list WHERE name='main'").Scan(&databasePath); err != nil {
		t.Fatal(err)
	}
	root := strings.TrimSuffix(databasePath, "/conversations.sqlite3")
	reopened, err := db.Open(ctx, root)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	store, err := blob.New(ctx, reopened, config.Env{DataRoot: root, BlobBackend: "localfs", MaxFileBytes: 1 << 20})
	if err != nil {
		t.Fatal(err)
	}
	recovered := New(reopened, store, nil, Demo{}, 2, s.Log)
	q := queueTest(t, recovered, c.ID)
	if !q.Paused || len(q.Messages) != 1 {
		t.Fatalf("restart lost queue: %+v", q)
	}
	if _, err := recovered.ChangeQueue(ctx, "one", c.ID, "", "resume", q.Version); err != nil {
		t.Fatal(err)
	}
	if err := recovered.promoteQueues(ctx); err != nil {
		t.Fatal(err)
	}
	if err := recovered.run(ctx, nextJob(t, recovered, c.ID)); err != nil {
		t.Fatal(err)
	}
	if len(queueTest(t, recovered, c.ID).Messages) != 0 {
		t.Fatal("restarted queue not consumed")
	}
}

func TestFinishAndStopCannotCompleteTwice(t *testing.T) {
	for range 10 {
		s := testService(t)
		ctx := context.Background()
		c, _ := s.Create(ctx, "one", "", false)
		submitTest(t, s, c.ID, "first", "steer")
		j := nextJob(t, s, c.ID)
		state, err := s.begin(ctx, j)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := s.receive(ctx, j, state); err != nil {
			t.Fatal(err)
		}
		state.Final = "answer"
		state.Complete = true
		submitTest(t, s, c.ID, "queued", "queue")
		var wg sync.WaitGroup
		wg.Go(func() {
			_, err := s.complete(ctx, j, state)
			if err != nil && !errors.Is(err, context.Canceled) {
				t.Error(err)
			}
		})
		wg.Go(func() {
			if err := s.Stop(ctx, "one", c.ID, false, j.turn); err != nil {
				t.Error(err)
			}
		})
		wg.Wait()
		var count int
		if err := s.DB.QueryRowContext(ctx, "SELECT count(*) FROM messages WHERE id=?", j.turn+":answer").Scan(&count); err != nil {
			t.Fatal(err)
		}
		if count > 1 {
			t.Fatal("duplicate answer")
		}
		if len(queueTest(t, s, c.ID).Messages) != 1 {
			t.Fatal("pending input lost")
		}
	}
}

func TestPausedQueueSteerResumesRemainingMessages(t *testing.T) {
	s := testService(t)
	ctx := context.Background()
	c, _ := s.Create(ctx, "one", "", false)
	submitTest(t, s, c.ID, "first", "steer")
	j := nextJob(t, s, c.ID)
	state, err := s.begin(ctx, j)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.receive(ctx, j, state); err != nil {
		t.Fatal(err)
	}
	submitTest(t, s, c.ID, "queued one", "queue")
	second := submitTest(t, s, c.ID, "queued two", "queue")
	if err := s.Stop(ctx, "one", c.ID, false); err != nil {
		t.Fatal(err)
	}
	q := queueTest(t, s, c.ID)
	result, err := s.ChangeQueue(ctx, "one", c.ID, second.MessageID, "steer", q.Version)
	if err != nil {
		t.Fatal(err)
	}
	if result.Queue.Paused || len(result.Queue.Messages) != 1 {
		t.Fatalf("steer did not resume queue: %+v", result)
	}
	if err := s.run(ctx, nextJob(t, s, c.ID)); err != nil {
		t.Fatal(err)
	}
	if err := s.promoteQueues(ctx); err != nil {
		t.Fatal(err)
	}
	if err := s.run(ctx, nextJob(t, s, c.ID)); err != nil {
		t.Fatal(err)
	}
	got := transcript(t, s, c.ID)
	if got[len(got)-3] != "assistant:Clara 演示回复：queued two" || got[len(got)-1] != "assistant:Clara 演示回复：queued one" {
		t.Fatalf("steer did not go first: %v", got)
	}
}

func TestClearQueueAndSendRollsBackOnQuotaFailure(t *testing.T) {
	s := testService(t)
	ctx := context.Background()
	c, _ := s.Create(ctx, "one", "", false)
	submitTest(t, s, c.ID, "first", "steer")
	submitTest(t, s, c.ID, "queued", "queue")
	if err := s.Stop(ctx, "one", c.ID, false); err != nil {
		t.Fatal(err)
	}
	q := queueTest(t, s, c.ID)
	another, _ := s.Create(ctx, "one", "", false)
	submitTest(t, s, another.ID, "occupy slot", "steer")
	s.QuotaConcurrentTurns = 1
	_, err := s.Submit(ctx, "one", c.ID, SubmitInput{Text: "replacement", Mode: "steer", QueueAction: "clear", QueueVersion: q.Version})
	if !errors.Is(err, ErrBusy) {
		t.Fatalf("quota not enforced: %v", err)
	}
	after := queueTest(t, s, c.ID)
	if !reflect.DeepEqual(q, after) {
		t.Fatalf("failed send cleared queue: %+v", after)
	}
}

func TestUnknownToolOutcomePreventsQueueResume(t *testing.T) {
	s := testService(t)
	ctx := context.Background()
	c, _ := s.Create(ctx, "one", "", false)
	submitTest(t, s, c.ID, "first", "steer")
	j := nextJob(t, s, c.ID)
	state, err := s.begin(ctx, j)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.receive(ctx, j, state); err != nil {
		t.Fatal(err)
	}
	state.Staged = []model.Message{{Role: model.MessageRoleAssistant, Content: []model.MessagePart{model.ToolCallPart{ToolCallID: "unknown", ToolName: "exec_command", Input: `{"cmd":"unknown"}`}}}}
	state.Effects = map[string]bool{"unknown": true}
	if err := s.save(ctx, j, state); err != nil {
		t.Fatal(err)
	}
	queued := submitTest(t, s, c.ID, "next", "queue")
	if err := s.Stop(ctx, "one", c.ID, false); err != nil {
		t.Fatal(err)
	}
	q := queueTest(t, s, c.ID)
	for _, action := range []string{"resume", "steer"} {
		if _, err := s.ChangeQueue(ctx, "one", c.ID, queued.MessageID, action, q.Version); !errors.Is(err, ErrConfirmation) {
			t.Fatalf("unknown effect bypassed by %s: %v", action, err)
		}
	}
	if err := s.ConfirmInterrupted(ctx, "one", c.ID, j.turn); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ChangeQueue(ctx, "one", c.ID, "", "resume", q.Version); err != nil {
		t.Fatal(err)
	}
}

func TestLegacyMessageRetryDoesNotStartAnotherTurn(t *testing.T) {
	s := testService(t)
	ctx := context.Background()
	c, _ := s.Create(ctx, "one", "", false)
	turn, err := s.Send(ctx, "one", c.ID, "old request", "", "stable", "user")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.run(ctx, nextJob(t, s, c.ID)); err != nil {
		t.Fatal(err)
	}
	result, err := s.Submit(ctx, "one", c.ID, SubmitInput{Text: "old request", RequestID: "stable"})
	if err != nil || result.TurnID != turn || result.Status != "delivered" {
		t.Fatalf("legacy retry was not recognized: %+v %v", result, err)
	}
	var count int
	if err := s.DB.QueryRowContext(ctx, "SELECT count(*) FROM runs WHERE conversation_id=?", c.ID).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 1 {
		t.Fatal("legacy retry created an additional turn")
	}
	if _, err := s.Submit(ctx, "one", c.ID, SubmitInput{Text: "different", RequestID: "stable"}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("legacy retry accepted different content: %v", err)
	}
}
