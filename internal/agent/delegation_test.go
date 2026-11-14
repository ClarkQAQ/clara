package agent

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"clara-cloud/internal/blob"
	"clara-cloud/internal/config"
	"clara-cloud/internal/db"
	"clara-cloud/internal/db/query"
	"clara-code/pkg/model"
	"clara-code/pkg/util/id"
)

func supervisorTest(t *testing.T, s *Service) (job, *checkpoint) {
	t.Helper()
	ctx := context.Background()
	c, err := s.Clara.Ensure(ctx, "one")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Clara.Enqueue(ctx, "one", c.ID, "tick", "delegate", id.New("tick")); err != nil {
		t.Fatal(err)
	}
	j := nextJob(t, s, c.ID)
	state, err := s.begin(ctx, j)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.receive(ctx, j, state); err != nil {
		t.Fatal(err)
	}
	return j, state
}

func ordinaryTest(t *testing.T, s *Service) query.Conversation {
	t.Helper()
	c, err := s.Create(context.Background(), "one", "目标对话", false)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func dispatchTest(t *testing.T, s *Service, j job, in manageInput) DispatchReceipt {
	t.Helper()
	if in.Action == "" {
		in.Action = "send"
	}
	receipt, err := s.dispatchMessage(context.Background(), j, id.New("call"), in)
	if err != nil {
		t.Fatal(err)
	}
	return receipt
}

func callbackTest(t *testing.T, s *Service, id string) DelegationEvent {
	t.Helper()
	var raw string
	if err := s.DB.QueryRowContext(context.Background(), "SELECT result FROM delegations WHERE id=?", id).Scan(&raw); err != nil {
		t.Fatal(err)
	}
	var event DelegationEvent
	if err := json.Unmarshal([]byte(raw), &event); err != nil {
		t.Fatalf("callback %q: %v", raw, err)
	}
	return event
}

func countTest(t *testing.T, s *Service, want int, query string, args ...any) {
	t.Helper()
	var got int
	if err := s.DB.QueryRowContext(context.Background(), query, args...).Scan(&got); err != nil || got != want {
		t.Fatalf("%s: got %d want %d: %v", query, got, want, err)
	}
}

func TestManagerDispatchIdempotencyAndCallback(t *testing.T) {
	s := testService(t)
	ctx := context.Background()
	j, state := supervisorTest(t, s)
	c := ordinaryTest(t, s)
	call := id.New("call")
	in := manageInput{Action: "send", ID: c.ID, Text: "执行委派"}
	raw, _ := json.Marshal(in)
	if len(j.turn+"-"+id.New("dispatch")) <= 100 {
		t.Fatal("fixture does not reproduce long request IDs")
	}
	invoke := func() DispatchReceipt {
		t.Helper()
		result, err := s.manageTool(j).Run(ctx, model.ToolCall{ID: call, Name: "manage_conversations", Input: string(raw)})
		if err != nil || result.IsError {
			t.Fatalf("manage send: %+v %v", result, err)
		}
		var receipt DispatchReceipt
		if err := json.Unmarshal([]byte(result.Content), &receipt); err != nil {
			t.Fatal(err)
		}
		return receipt
	}
	first := invoke()
	if first.TurnID == "" || first.MessageID == "" || first.ID == "" {
		t.Fatalf("missing receipt: %+v", first)
	}
	if second := invoke(); second != first {
		t.Fatalf("duplicate receipt: %+v %+v", first, second)
	}
	in.Text = "changed"
	if _, err := s.dispatchMessage(ctx, j, call, in); !errors.Is(err, ErrInvalid) {
		t.Fatalf("conflicting replay: %v", err)
	}
	countTest(t, s, 1, "SELECT count(*) FROM delegations")
	countTest(t, s, 1, "SELECT count(*) FROM messages WHERE id=? AND role='clara' AND source_agent_id=? AND source_name='Clara'", first.MessageID, j.conversation)
	staged := &checkpoint{Staged: []model.Message{{Role: model.MessageRoleAssistant, Content: []model.MessagePart{model.ToolCallPart{ToolCallID: call, ToolName: "manage_conversations", Input: string(raw)}}}}, Effects: map[string]bool{call: true}}
	if err := recoverDeliveries(ctx, s.DB, j.turn, staged); err != nil {
		t.Fatal(err)
	}
	if staged.recoverPending() {
		t.Fatal("committed dispatch became unknown after checkpoint recovery")
	}
	if _, err := s.complete(ctx, j, state); err != nil {
		t.Fatal(err)
	}
	if err := s.run(ctx, nextJob(t, s, c.ID)); err != nil {
		t.Fatal(err)
	}
	event := callbackTest(t, s, first.ID)
	if event.Status != "completed" || !event.Read || !strings.Contains(event.Answer, "执行委派") {
		t.Fatalf("callback: %+v", event)
	}
	if err := s.DB.Transaction(ctx, func(tx *sql.Tx) error { return finishDelegations(ctx, tx, first.TurnID, "completed", "duplicate", "") }); err != nil {
		t.Fatal(err)
	}
	countTest(t, s, 1, "SELECT count(*) FROM resident_events WHERE kind='delegation'")
	countTest(t, s, 1, "SELECT count(*) FROM messages WHERE role='callback'")
	if err := s.Clara.promoteEvents(ctx); err != nil {
		t.Fatal(err)
	}
	if err := s.execute(ctx, nextJob(t, s, j.conversation), s.Clara.stream, s.Clara.checkReply); err != nil {
		t.Fatal(err)
	}
	countTest(t, s, 1, "SELECT count(*) FROM resident_events WHERE kind='delegation' AND delivered=1")
	countTest(t, s, 1, "SELECT count(*) FROM messages WHERE conversation_id=? AND role='assistant'", j.conversation)
}

func TestDelegationTerminalStates(t *testing.T) {
	for _, status := range []string{"completed", "failed", "stopped", "interrupted"} {
		t.Run(status, func(t *testing.T) {
			s := testService(t)
			ctx := context.Background()
			j, _ := supervisorTest(t, s)
			c := ordinaryTest(t, s)
			d := dispatchTest(t, s, j, manageInput{ID: c.ID, Text: "任务"})
			target := nextJob(t, s, c.ID)
			state, err := s.begin(ctx, target)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := s.receive(ctx, target, state); err != nil {
				t.Fatal(err)
			}
			state.Final = "执行结果"
			if err := s.finish(ctx, target, state, status, "测试原因"); err != nil {
				t.Fatal(err)
			}
			e := callbackTest(t, s, d.ID)
			if e.Status != status || !e.Read || e.Answer != "执行结果" || e.Error != "测试原因" {
				t.Fatalf("%+v", e)
			}
		})
	}
}

func TestDelegationQueueCancellationAndBoundary(t *testing.T) {
	for _, action := range []string{"remove", "clear", "archive", "delete", "stop", "complete_unread"} {
		t.Run(action, func(t *testing.T) {
			s := testService(t)
			ctx := context.Background()
			j, _ := supervisorTest(t, s)
			c := ordinaryTest(t, s)
			submitTest(t, s, c.ID, "用户正在执行", "steer")
			d := dispatchTest(t, s, j, manageInput{ID: c.ID, Text: "主 Agent 排队"})
			if d.TurnID != "" || d.Status != "queued" {
				t.Fatalf("default send interrupted active run: %+v", d)
			}
			q := queueTest(t, s, c.ID)
			if len(q.Messages) != 1 || q.Messages[0].Role != "clara" || q.Messages[0].SourceAgentID != j.conversation {
				t.Fatalf("queue identity: %+v", q)
			}
			if _, err := s.ChangeQueue(ctx, "one", c.ID, d.MessageID, "withdraw", q.Version); !errors.Is(err, ErrInvalid) {
				t.Fatalf("manager message converted into user draft: %v", err)
			}
			switch action {
			case "remove":
				if _, err := s.ChangeQueue(ctx, "one", c.ID, d.MessageID, "remove", q.Version); err != nil {
					t.Fatal(err)
				}
			case "clear":
				if err := s.Stop(ctx, "one", c.ID, false); err != nil {
					t.Fatal(err)
				}
				q = queueTest(t, s, c.ID)
				if _, err := s.Submit(ctx, "one", c.ID, SubmitInput{Text: "替代任务", Mode: "steer", QueueAction: "clear", QueueVersion: q.Version}); err != nil {
					t.Fatal(err)
				}
			case "archive", "delete":
				if err := s.Stop(ctx, "one", c.ID, false); err != nil {
					t.Fatal(err)
				}
				if action == "archive" {
					v := true
					if _, err := s.Update(ctx, "one", c.ID, nil, &v, nil, false); err != nil {
						t.Fatal(err)
					}
				} else if err := s.Delete(ctx, "one", c.ID, false); err != nil {
					t.Fatal(err)
				}
			case "stop", "complete_unread":
				if _, err := s.ChangeQueue(ctx, "one", c.ID, d.MessageID, "steer", q.Version); err != nil {
					t.Fatal(err)
				}
				if action == "stop" {
					if err := s.Stop(ctx, "one", c.ID, false); err != nil {
						t.Fatal(err)
					}
				} else {
					target := nextJob(t, s, c.ID)
					state, err := s.begin(ctx, target)
					if err != nil {
						t.Fatal(err)
					}
					if _, err := s.complete(ctx, target, state); err != nil {
						t.Fatal(err)
					}
					countTest(t, s, 0, "SELECT count(*) FROM resident_events WHERE kind='delegation'")
					countTest(t, s, 1, "SELECT count(*) FROM delegations WHERE id=? AND status='pending' AND turn_id=''", d.ID)
					if err := s.promoteQueues(ctx); err != nil {
						t.Fatal(err)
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
				}
			}
			e := callbackTest(t, s, d.ID)
			want := "canceled"
			if action == "complete_unread" {
				want = "completed"
			}
			if e.Status != want {
				t.Fatalf("callback: %+v", e)
			}
			countTest(t, s, 1, "SELECT count(*) FROM resident_events WHERE kind='delegation'")
		})
	}
}

func TestManagerScopeInspectAndApproval(t *testing.T) {
	s := testService(t)
	ctx := context.Background()
	j, _ := supervisorTest(t, s)
	c := ordinaryTest(t, s)
	view, err := s.inspectConversation(ctx, c, 0)
	if err != nil || view.State != "idle" || view.Messages == nil || len(view.Messages) != 0 {
		t.Fatalf("empty: %+v %v", view, err)
	}
	other, err := s.Create(ctx, "two", "其他账号", false)
	if err != nil {
		t.Fatal(err)
	}
	for _, target := range []string{other.ID, j.conversation} {
		if _, err := s.manage(ctx, j, "scope", manageInput{Action: "send", ID: target, Text: "不允许"}); err == nil {
			t.Fatal("invalid target allowed")
		}
	}
	if err := s.SetPlanMode(ctx, "one", c.ID, true); err != nil {
		t.Fatal(err)
	}
	dispatchTest(t, s, j, manageInput{ID: c.ID, Text: "PLAN_TEST"})
	if err := s.run(ctx, nextJob(t, s, c.ID)); err != nil {
		t.Fatal(err)
	}
	c, err = s.Get(ctx, "one", c.ID)
	if err != nil {
		t.Fatal(err)
	}
	view, err = s.inspectConversation(ctx, c, 0)
	if err != nil || view.PlanMessageID == "" {
		t.Fatalf("plan inspect: %+v %v", view, err)
	}
	approved := dispatchTest(t, s, j, manageInput{Action: "approve_plan", ID: c.ID, MessageID: view.PlanMessageID})
	countTest(t, s, 1, "SELECT count(*) FROM messages WHERE id=? AND role='clara' AND source_agent_id=?", approved.MessageID, j.conversation)
	if err := s.run(ctx, nextJob(t, s, c.ID)); err != nil {
		t.Fatal(err)
	}
	if event := callbackTest(t, s, approved.ID); event.Status != "completed" {
		t.Fatalf("approval: %+v", event)
	}
	archived := true
	if _, err := s.Update(ctx, "one", c.ID, nil, &archived, nil, true); err != nil {
		t.Fatal(err)
	}
	result, err := s.manage(ctx, j, "list", manageInput{Action: "list"})
	if err != nil || len(result.([]query.Conversation)) != 1 {
		t.Fatalf("list archived: %+v %v", result, err)
	}
	if _, err := s.manage(ctx, j, "inspect", manageInput{Action: "inspect", ID: c.ID}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.manage(ctx, j, "rename", manageInput{Action: "rename", ID: c.ID, Title: "no"}); !errors.Is(err, ErrArchived) {
		t.Fatalf("archived write: %v", err)
	}
}

func TestDelegationCallbackSurvivesRestartPauseAndQuota(t *testing.T) {
	s := testService(t)
	ctx := context.Background()
	j, state := supervisorTest(t, s)
	c := ordinaryTest(t, s)
	d := dispatchTest(t, s, j, manageInput{ID: c.ID, Text: "重启后回调"})
	if _, err := s.complete(ctx, j, state); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ControlClara(ctx, "one", j.conversation, "pause"); err != nil {
		t.Fatal(err)
	}
	if err := s.run(ctx, nextJob(t, s, c.ID)); err != nil {
		t.Fatal(err)
	}
	var root string
	rows, err := s.DB.QueryContext(ctx, "PRAGMA database_list")
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var seq int
		var name, path string
		if err := rows.Scan(&seq, &name, &path); err != nil {
			t.Fatal(err)
		}
		if name == "main" {
			root = strings.TrimSuffix(path, "/conversations.sqlite3")
		}
	}
	rows.Close()
	if err := s.DB.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := db.Open(ctx, root)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { reopened.Close() })
	store, err := blob.New(ctx, reopened, config.Env{DataRoot: root, BlobBackend: "localfs", MaxFileBytes: 1 << 20})
	if err != nil {
		t.Fatal(err)
	}
	s = New(reopened, store, nil, Demo{}, 2, s.Log)
	if err := s.Clara.promoteEvents(ctx); err != nil {
		t.Fatal(err)
	}
	countTest(t, s, 1, "SELECT count(*) FROM resident_events WHERE kind='delegation' AND run_id='' AND delivered=0")
	if _, err := s.ControlClara(ctx, "one", j.conversation, "restart"); err != nil {
		t.Fatal(err)
	}
	s.QuotaConcurrentTurns = 1
	busy := ordinaryTest(t, s)
	submitTest(t, s, busy.ID, "占用配额", "steer")
	if err := s.Clara.promoteEvents(ctx); err != nil {
		t.Fatal(err)
	}
	countTest(t, s, 1, "SELECT count(*) FROM resident_events WHERE kind='delegation' AND run_id=''")
	if err := s.Stop(ctx, "one", busy.ID, false); err != nil {
		t.Fatal(err)
	}
	if err := s.Clara.promoteEvents(ctx); err != nil {
		t.Fatal(err)
	}
	if err := s.execute(ctx, nextJob(t, s, j.conversation), s.Clara.stream, s.Clara.checkReply); err != nil {
		t.Fatal(err)
	}
	countTest(t, s, 1, "SELECT count(*) FROM resident_events WHERE kind='delegation' AND delivered=1")
	if e := callbackTest(t, s, d.ID); e.Status != "completed" {
		t.Fatalf("%+v", e)
	}
}

func TestDelegatedQuestionYieldsSlotAndAnswerRace(t *testing.T) {
	s := testService(t)
	s.MaxTurns = 2
	s.QuotaConcurrentTurns = 1
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	j, state := supervisorTest(t, s)
	c := ordinaryTest(t, s)
	if err := s.SetPlanMode(ctx, "one", c.ID, true); err != nil {
		t.Fatal(err)
	}
	d := dispatchTest(t, s, j, manageInput{ID: c.ID, Text: "先询问"})
	if d.Status != "queued" {
		t.Fatalf("quota should durably queue dispatch: %+v", d)
	}
	if _, err := s.complete(ctx, j, state); err != nil {
		t.Fatal(err)
	}
	if err := s.promoteQueues(ctx); err != nil {
		t.Fatal(err)
	}
	target := nextJob(t, s, c.ID)
	_, release, ok := s.acquire(ctx, target)
	if !ok {
		t.Fatal("acquire target")
	}
	state, err := s.begin(ctx, target)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.receive(ctx, target, state); err != nil {
		t.Fatal(err)
	}
	request, err := s.openQuestion(ctx, target, "question", questionInput{
		Questions: []question{{ID: "choice", Text: "选择", Options: []string{"一", "二"}}},
	}, model.Usage{})
	if err != nil {
		t.Fatal(err)
	}
	s.release(target, release)
	if runnable, err := s.DB.Q.AgentRunnableOrdinaryRuns(ctx); err != nil || len(runnable) != 0 {
		t.Fatalf("waiting turn was runnable: %v, %v", runnable, err)
	}
	if err := s.Clara.promoteEvents(ctx); err != nil {
		t.Fatal(err)
	}
	parent := nextJob(t, s, j.conversation)
	_, parentCancel, ok := s.acquire(ctx, parent)
	if !ok {
		t.Fatal("waiting target starved supervisor")
	}
	parentState, err := s.begin(ctx, parent)
	if err != nil {
		t.Fatal(err)
	}
	var group sync.WaitGroup
	answers := make(chan error, 2)
	for _, answer := range []string{"一", "二"} {
		group.Go(func() {
			answers <- s.Answer(ctx, "one", c.ID, target.turn, request.Sequence, map[string]string{"choice": answer})
		})
	}
	group.Wait()
	close(answers)
	success := 0
	for err := range answers {
		if err == nil {
			success++
		} else if !errors.Is(err, ErrInvalid) {
			t.Fatal(err)
		}
	}
	if success != 1 {
		t.Fatalf("answer race accepted %d", success)
	}
	if runnable, err := s.DB.Q.AgentRunnableOrdinaryRuns(ctx); err != nil || len(runnable) != 1 || runnable[0].RunID != target.turn {
		t.Fatalf("answered turn was not runnable: %v, %v", runnable, err)
	}
	if _, cancel, ok := s.acquire(ctx, target); ok {
		s.release(target, cancel)
		t.Fatal("target resumed before the account slot was released")
	}
	if _, err := s.complete(ctx, parent, parentState); err != nil {
		t.Fatal(err)
	}
	s.release(parent, parentCancel)
	if _, cancel, ok := s.acquire(ctx, target); ok {
		defer s.release(target, cancel)
	} else {
		t.Fatal("target could not resume after the account slot was released")
	}
	if err := s.finish(ctx, target, state, "completed", ""); err != nil {
		t.Fatal(err)
	}
}

func TestDelegationMultipleSteersAndAttachments(t *testing.T) {
	s := testService(t)
	ctx := context.Background()
	j, _ := supervisorTest(t, s)
	c := ordinaryTest(t, s)
	first := dispatchTest(t, s, j, manageInput{ID: c.ID, Text: "first"})
	second := dispatchTest(t, s, j, manageInput{ID: c.ID, Text: "second", Mode: "steer"})
	if first.TurnID != second.TurnID {
		t.Fatal("steer started another run")
	}
	target := nextJob(t, s, c.ID)
	state, err := s.begin(ctx, target)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.receive(ctx, target, state); err != nil {
		t.Fatal(err)
	}
	if _, err := s.DB.ExecContext(ctx, "INSERT INTO messages(id,conversation_id,turn_id,role,body,created_at) VALUES(?,?,?,'attachment',?,?)", "output", c.ID, target.turn, `{"path":"/result.txt","name":"result.txt"}`, now()); err != nil {
		t.Fatal(err)
	}
	if _, err := s.complete(ctx, target, state); err != nil {
		t.Fatal(err)
	}
	for _, d := range []DispatchReceipt{first, second} {
		if e := callbackTest(t, s, d.ID); len(e.Attachments) != 1 || !e.Read {
			t.Fatalf("%+v", e)
		}
	}
	countTest(t, s, 2, "SELECT count(*) FROM resident_events WHERE kind='delegation'")
}

func TestDelegationQuestionRecovery(t *testing.T) {
	s := testService(t)
	ctx := context.Background()
	c := ordinaryTest(t, s)
	if err := s.SetPlanMode(ctx, "one", c.ID, true); err != nil {
		t.Fatal(err)
	}
	submitTest(t, s, c.ID, "ask", "steer")
	j := nextJob(t, s, c.ID)
	state, err := s.begin(ctx, j)
	if err != nil {
		t.Fatal(err)
	}
	input := `{"questions":[{"id":"q","text":"question"}]}`
	request, err := s.openQuestion(ctx, j, "ask", questionInput{Questions: []question{{ID: "q", Text: "question"}}}, model.Usage{})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Answer(ctx, "one", c.ID, j.turn, request.Sequence, map[string]string{"q": "answer"}); err != nil {
		t.Fatal(err)
	}
	state.Staged = []model.Message{{Role: model.MessageRoleAssistant, Content: []model.MessagePart{model.ToolCallPart{ToolCallID: "ask", ToolName: "request_user_input", Input: input}}}}
	if err := s.recoverQuestions(ctx, j, state); err != nil {
		t.Fatal(err)
	}
	if state.recoverPending() {
		t.Fatal("answered question recovered as unknown side effect")
	}
	countTest(t, s, 1, "SELECT count(*) FROM events WHERE turn_id=? AND kind='question'", j.turn)
	if !strings.Contains(fmt.Sprint(state.History), "answer") {
		t.Fatal("answer not recovered")
	}
}

func TestSupervisorCreatesDelegatesAnswersAndReceivesCallback(t *testing.T) {
	s := testService(t)
	s.MaxTurns = 1
	s.QuotaConcurrentTurns = 1
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	parent, err := s.Clara.Ensure(ctx, "one")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Submit(ctx, "one", parent.ID, SubmitInput{Text: "DELEGATION_TEST ASK"}); err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() { defer close(done); s.Run(ctx) }()
	defer func() { cancel(); <-done }()
	for {
		var complete bool
		if err := s.DB.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM messages WHERE conversation_id=? AND role='assistant' AND body LIKE '委派结果：%completed')`, parent.ID).Scan(&complete); err != nil {
			t.Fatal(err)
		}
		if complete {
			break
		}
		select {
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		case <-time.After(20 * time.Millisecond):
		}
	}
	countTest(t, s, 1, "SELECT count(*) FROM delegations WHERE status='completed'")
	countTest(t, s, 2, "SELECT count(*) FROM resident_events WHERE kind='delegation' AND delivered=1")
	countTest(t, s, 1, "SELECT count(*) FROM events WHERE kind='question.answered'")
	countTest(t, s, 1, "SELECT count(*) FROM conversations WHERE kind='ordinary'")
}
