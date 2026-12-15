package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"clara/internal/blob"
	"clara/internal/config"
	"clara/internal/db/ent"
	"clara/internal/db/ent/conversation"
	"clara/internal/db/ent/delegation"
	"clara/internal/db/ent/event"
	"clara/internal/db/ent/message"
	"clara/internal/db/ent/residentevent"
	"clara/internal/db/ent/run"
	"clara/internal/db/entstore"
	"clara/internal/testutil"
	"clara/internal/testutil/billingfixture"
	"clara/pkg/model"
	"clara/pkg/util/id"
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

func ordinaryTest(t *testing.T, s *Service) *ent.Conversation {
	t.Helper()
	c, err := s.Create(context.Background(), "one", "\u76ee\u6807\u5bf9\u8bdd", false)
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
	row, err := s.DB.Delegation.Get(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	var event DelegationEvent
	raw := row.Result
	if err := json.Unmarshal([]byte(raw), &event); err != nil {
		t.Fatalf("callback %q: %v", raw, err)
	}
	return event
}

func countTest(t *testing.T, want int, query interface {
	Count(context.Context) (int, error)
}) {
	t.Helper()
	got, err := query.Count(t.Context())
	if err != nil || got != want {
		t.Fatalf("%T: got %d want %d: %v", query, got, want, err)
	}
}

func runnableOrdinaryForTest(ctx context.Context, client *ent.Client) ([]*ent.Run, error) {
	return client.Run.Query().Where(run.KindEQ(run.KindOrdinary), activeRunState(), withoutSynchronousQuestion(),
		run.HasConversationWith(conversation.PausedEQ(false), conversation.Not(conversation.HasRunsWith(unconfirmedRun())))).All(ctx)
}

func TestManagerDispatchIdempotencyAndCallback(t *testing.T) {
	s := testService(t)
	ctx := context.Background()
	j, state := supervisorTest(t, s)
	c := ordinaryTest(t, s)
	call := strings.Repeat("call-", 25)
	in := manageInput{Action: "send", ID: c.ID, Text: "\u6267\u884c\u59d4\u6d3e"}
	raw, _ := json.Marshal(in)
	if len(j.turn+"-"+call) <= 100 {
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
	countTest(t, 1, s.DB.Delegation.Query())
	countTest(t, 1, s.DB.Message.Query().Where(message.KeyEQ(first.MessageID), message.RoleEQ("clara"),
		message.SourceAgentIDEQ(j.conversation), message.SourceNameEQ("Clara")))
	staged := &checkpoint{Staged: []model.Message{{Role: model.MessageRoleAssistant, Content: []model.MessagePart{model.ToolCallPart{ToolCallID: call, ToolName: "manage_conversations", Input: string(raw)}}}}, Effects: map[string]bool{call: true}}
	if err := recoverDeliveries(ctx, s.DB.Client, j.turn, staged); err != nil {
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
	if event.Status != "completed" || !event.Read || !strings.Contains(event.Answer, "\u6267\u884c\u59d4\u6d3e") {
		t.Fatalf("callback: %+v", event)
	}
	if err := s.DB.Write(ctx, func(tx *ent.Tx) error {
		return finishDelegations(ctx, s.DB, tx, first.TurnID, "completed", "duplicate", "", 0)
	}); err != nil {
		t.Fatal(err)
	}
	countTest(t, 1, s.DB.ResidentEvent.Query().Where(residentevent.KindEQ("delegation")))
	countTest(t, 1, s.DB.Message.Query().Where(message.RoleEQ("callback")))
	if err := s.Clara.promoteEvents(ctx); err != nil {
		t.Fatal(err)
	}
	if err := s.execute(ctx, nextJob(t, s, j.conversation), s.Clara.stream, s.Clara.checkReply); err != nil {
		t.Fatal(err)
	}
	countTest(t, 1, s.DB.ResidentEvent.Query().Where(residentevent.KindEQ("delegation"), residentevent.DeliveredEQ(true)))
	countTest(t, 1, s.DB.Message.Query().Where(message.ConversationIDEQ(j.conversation), message.RoleEQ("assistant")))
}

func TestDelegationTerminalStates(t *testing.T) {
	for _, status := range []string{"completed", "failed", "stopped", "interrupted"} {
		t.Run(status, func(t *testing.T) {
			s := testService(t)
			ctx := context.Background()
			j, _ := supervisorTest(t, s)
			c := ordinaryTest(t, s)
			d := dispatchTest(t, s, j, manageInput{ID: c.ID, Text: "\u4efb\u52a1"})
			target := nextJob(t, s, c.ID)
			state, err := s.begin(ctx, target)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := s.receive(ctx, target, state); err != nil {
				t.Fatal(err)
			}
			state.Final = "\u6267\u884c\u7ed3\u679c"
			if err := s.finish(ctx, target, state, status, "\u6d4b\u8bd5\u539f\u56e0"); err != nil {
				t.Fatal(err)
			}
			e := callbackTest(t, s, d.ID)
			if e.Status != status || !e.Read || e.Answer != "\u6267\u884c\u7ed3\u679c" || e.Error != "\u6d4b\u8bd5\u539f\u56e0" {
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
			submitTest(t, s, c.ID, "\u7528\u6237\u6b63\u5728\u6267\u884c", "steer")
			d := dispatchTest(t, s, j, manageInput{ID: c.ID, Text: "\u4e3b Agent \u6392\u961f"})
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
				if _, err := s.Submit(ctx, "one", c.ID, SubmitInput{Text: "\u66ff\u4ee3\u4efb\u52a1", Mode: "steer", QueueAction: "clear", QueueVersion: q.Version}); err != nil {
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
					countTest(t, 0, s.DB.ResidentEvent.Query().Where(residentevent.KindEQ("delegation")))
					countTest(t, 1, s.DB.Delegation.Query().Where(delegation.IDEQ(d.ID), delegation.StatusEQ("pending"), delegation.TurnIDEQ("")))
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
			countTest(t, 1, s.DB.ResidentEvent.Query().Where(residentevent.KindEQ("delegation")))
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
	other, err := s.Create(ctx, "two", "\u5176\u4ed6\u8d26\u53f7", false)
	if err != nil {
		t.Fatal(err)
	}
	for _, target := range []string{other.ID, j.conversation} {
		if _, err := s.manage(ctx, j, "scope", manageInput{Action: "send", ID: target, Text: "\u4e0d\u5141\u8bb8"}); err == nil {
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
	approval := manageInput{Action: "approve_plan", ID: c.ID, MessageID: view.PlanMessageID}
	approved, err := s.dispatchMessage(ctx, j, "approve-call", approval)
	if err != nil {
		t.Fatal(err)
	}
	source := dispatchSource{Run: j.turn, Call: "approve-call"}
	legacy := legacyApprovalDispatchHash(c.ID, SubmitInput{ReplyTo: view.PlanMessageID, RequestID: source.legacyID(), Mode: "steer", Paths: []string{}})
	if err := s.DB.Delegation.UpdateOneID(approved.ID).SetRequestHash(legacy).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	if retry, err := s.dispatchMessage(ctx, j, "approve-call", approval); err != nil || retry != approved {
		t.Fatalf("legacy approval dispatch retry: %+v, %v", retry, err)
	}
	countTest(t, 1, s.DB.Message.Query().Where(message.KeyEQ(approved.MessageID), message.RoleEQ("clara"), message.SourceAgentIDEQ(j.conversation)))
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
	if err != nil || len(result.([]*ent.Conversation)) != 1 {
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
	ctx := t.Context()
	root := t.TempDir()
	cfg := config.Env{DataRoot: root, BlobBackend: "localfs", MaxFileBytes: 1 << 20}
	database, err := testutil.Open(ctx, root)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { database.Close() })
	billingfixture.Enable(t, database, 0)
	if err := testutil.Account(ctx, database, "one", "one@test.local"); err != nil {
		t.Fatal(err)
	}
	blobs, err := blob.New(ctx, database, cfg)
	if err != nil {
		t.Fatal(err)
	}
	s := New(database, blobs, nil, Demo{}, 2, nil)
	j, state := supervisorTest(t, s)
	c := ordinaryTest(t, s)
	d := dispatchTest(t, s, j, manageInput{ID: c.ID, Text: "\u91cd\u542f\u540e\u56de\u8c03"})
	if _, err := s.complete(ctx, j, state); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ControlClara(ctx, "one", j.conversation, "pause"); err != nil {
		t.Fatal(err)
	}
	if err := s.run(ctx, nextJob(t, s, c.ID)); err != nil {
		t.Fatal(err)
	}
	if err := s.DB.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := entstore.Open(ctx, entstore.Config{DataRoot: root})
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
	countTest(t, 1, s.DB.ResidentEvent.Query().Where(residentevent.KindEQ("delegation"), residentevent.RunIDEQ(""), residentevent.DeliveredEQ(false)))
	if _, err := s.ControlClara(ctx, "one", j.conversation, "restart"); err != nil {
		t.Fatal(err)
	}
	s.QuotaConcurrentTurns = 1
	busy := ordinaryTest(t, s)
	submitTest(t, s, busy.ID, "\u5360\u7528\u914d\u989d", "steer")
	if err := s.Clara.promoteEvents(ctx); err != nil {
		t.Fatal(err)
	}
	countTest(t, 1, s.DB.ResidentEvent.Query().Where(residentevent.KindEQ("delegation"), residentevent.RunIDEQ("")))
	if err := s.Stop(ctx, "one", busy.ID, false); err != nil {
		t.Fatal(err)
	}
	if err := s.Clara.promoteEvents(ctx); err != nil {
		t.Fatal(err)
	}
	if err := s.execute(ctx, nextJob(t, s, j.conversation), s.Clara.stream, s.Clara.checkReply); err != nil {
		t.Fatal(err)
	}
	countTest(t, 1, s.DB.ResidentEvent.Query().Where(residentevent.KindEQ("delegation"), residentevent.DeliveredEQ(true)))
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
	d := dispatchTest(t, s, j, manageInput{ID: c.ID, Text: "\u5148\u8be2\u95ee"})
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
		Questions: []question{{ID: "choice", Text: "\u9009\u62e9", Options: []string{"\u4e00", "\u4e8c"}}},
	}, model.Usage{})
	if err != nil {
		t.Fatal(err)
	}
	s.release(target, release)
	if runnable, err := runnableOrdinaryForTest(ctx, s.DB.Client); err != nil || len(runnable) != 0 {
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
	for _, answer := range []string{"\u4e00", "\u4e8c"} {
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
	if runnable, err := runnableOrdinaryForTest(ctx, s.DB.Client); err != nil || len(runnable) != 1 || runnable[0].ID != target.turn {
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
	if err := s.DB.Message.Create().SetKey("output").SetConversationID(c.ID).SetTurnID(target.turn).SetRole("assistant").
		SetBody("").SetAttachment(json.RawMessage(`{"path":"/result.txt","name":"result.txt"}`)).SetCreatedAt(now()).Exec(ctx); err != nil {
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
	countTest(t, 2, s.DB.ResidentEvent.Query().Where(residentevent.KindEQ("delegation")))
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
	countTest(t, 1, s.DB.Event.Query().Where(event.TurnIDEQ(j.turn), event.KindEQ("question")))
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
		complete, err := s.DB.Message.Query().Where(message.ConversationIDEQ(parent.ID), message.RoleEQ("assistant"),
			message.BodyHasPrefix("Delegation result: "), message.BodyHasSuffix("completed")).Exist(ctx)
		if err != nil {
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
	countTest(t, 1, s.DB.Delegation.Query().Where(delegation.StatusEQ("completed")))
	countTest(t, 2, s.DB.ResidentEvent.Query().Where(residentevent.KindEQ("delegation"), residentevent.DeliveredEQ(true)))
	countTest(t, 1, s.DB.Event.Query().Where(event.KindEQ("question.answered")))
	countTest(t, 1, s.DB.Conversation.Query().Where(conversation.KindEQ(conversation.KindOrdinary)))
}
