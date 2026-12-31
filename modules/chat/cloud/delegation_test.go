package conversation_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	ent "clara/ent/cloud"
	"clara/ent/cloud/conversation"
	"clara/ent/cloud/delegation"
	"clara/ent/cloud/event"
	"clara/ent/cloud/message"
	"clara/ent/cloud/residentevent"
	"clara/ent/cloud/run"
	"clara/internal/config"
	sessiontools "clara/internal/selected/agent/agent/session"
	"clara/internal/selected/agent/cloud"
	"clara/internal/selected/agent/cloud/agenttest"
	"clara/internal/selected/agent/cloud/demo"
	"clara/internal/selected/channels/agent"
	chats "clara/internal/selected/chat/cloud"
	"clara/internal/selected/chat/cloud/checkpoint"
	runevents "clara/internal/selected/chat/cloud/events"
	"clara/internal/selected/chat/cloud/host"
	chatsearch "clara/internal/selected/chat/cloud/search"
	"clara/internal/selected/storage/cloud"
	store "clara/internal/store/cloud"
	"clara/internal/testutil"
	"clara/internal/testutil/billingfixture"
	"clara/pkg/model"
	questiontool "clara/pkg/tool/question"
	"clara/pkg/tool/session"
)

func runnableOrdinaryForTest(ctx context.Context, client *ent.Client) ([]*ent.Run, error) {
	return client.Run.Query().Where(run.KindEQ(run.KindOrdinary), runevents.ActiveRunState(), runevents.WithoutSynchronousQuestion(),
		run.HasConversationWith(conversation.PausedEQ(false), conversation.Not(conversation.HasRunsWith(runevents.UnconfirmedRun())))).All(ctx)
}

func TestManagerDispatchIdempotencyAndCallback(t *testing.T) {
	s := agenttest.New(t)
	ctx := context.Background()
	j, state := agenttest.SupervisorTest(t, s)
	c := agenttest.OrdinaryTest(t, s)
	call := strings.Repeat("call-", 25)
	in := sessiontools.Request{Action: "send", ID: c.ID, Text: "\u6267\u884c\u59d4\u6d3e"}
	raw, _ := json.Marshal(session.Input{ID: in.ID, Text: in.Text})
	if len(j.Turn+"-"+call) <= 100 {
		t.Fatal("fixture does not reproduce long request IDs")
	}
	invoke := func() chats.DispatchReceipt {
		t.Helper()
		result, err := agenttest.KnowledgeFixtureTool(t, s.SessionTools.Tools(j), "clara__session__send").Run(ctx, model.ToolCall{ID: call, Input: string(raw)})
		if err != nil || result.IsError {
			t.Fatalf("manage send: %+v %v", result, err)
		}
		var receipt chats.DispatchReceipt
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
	if _, err := s.SessionTools.DispatchMessage(ctx, j, call, in); !errors.Is(err, host.ErrInvalid) {
		t.Fatalf("conflicting replay: %v", err)
	}
	agenttest.CountTest(t, 1, s.DB.Delegation.Query())
	agenttest.CountTest(t, 1, s.DB.Message.Query().Where(message.KeyEQ(first.MessageID), message.RoleEQ("clara"),
		message.SourceAgentIDEQ(j.Conversation), message.SourceNameEQ("Clara")))
	staged := &checkpoint.State{Staged: []model.Message{{Role: model.MessageRoleAssistant, Content: []model.MessagePart{model.ToolCallPart{ToolCallID: call, ToolName: "clara__session__send", Input: string(raw)}}}}, Effects: map[string]bool{call: true}}
	if err := messaging.RecoverDeliveries(ctx, s.DB.Client, j.Turn, staged); err != nil {
		t.Fatal(err)
	}
	if staged.RecoverPending() {
		t.Fatal("committed dispatch became unknown after checkpoint recovery")
	}
	if _, err := s.Execution.Complete(ctx, j, state); err != nil {
		t.Fatal(err)
	}
	if err := s.Execution.Run(ctx, agenttest.NextJob(t, s, c.ID)); err != nil {
		t.Fatal(err)
	}
	event := agenttest.CallbackTest(t, s, first.ID)
	if event.Status != "completed" || !event.Read || !strings.Contains(event.Answer, "\u6267\u884c\u59d4\u6d3e") {
		t.Fatalf("callback: %+v", event)
	}
	if err := s.DB.Write(ctx, func(tx *ent.Tx) error {
		return chats.FinishDelegations(ctx, s.DB, tx, first.TurnID, "completed", "duplicate", "", 0)
	}); err != nil {
		t.Fatal(err)
	}
	agenttest.CountTest(t, 1, s.DB.ResidentEvent.Query().Where(residentevent.KindEQ("delegation")))
	agenttest.CountTest(t, 1, s.DB.Message.Query().Where(message.RoleEQ("callback")))
	if err := s.Conversations.PromoteEvents(ctx); err != nil {
		t.Fatal(err)
	}
	if err := s.Execution.Execute(ctx, agenttest.NextJob(t, s, j.Conversation), s.Execution.StreamResident, s.Execution.CheckReply); err != nil {
		t.Fatal(err)
	}
	agenttest.CountTest(t, 1, s.DB.ResidentEvent.Query().Where(residentevent.KindEQ("delegation"), residentevent.DeliveredEQ(true)))
	agenttest.CountTest(t, 1, s.DB.Message.Query().Where(message.ConversationIDEQ(j.Conversation), message.RoleEQ("assistant")))
}

func TestDelegationTerminalStates(t *testing.T) {
	for _, status := range []string{"completed", "failed", "stopped", "interrupted"} {
		t.Run(status, func(t *testing.T) {
			s := agenttest.New(t)
			ctx := context.Background()
			j, _ := agenttest.SupervisorTest(t, s)
			c := agenttest.OrdinaryTest(t, s)
			d := agenttest.DispatchTest(t, s, j, sessiontools.Request{ID: c.ID, Text: "\u4efb\u52a1"})
			target := agenttest.NextJob(t, s, c.ID)
			state, err := s.Execution.Begin(ctx, target)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := s.Execution.Receive(ctx, target, state); err != nil {
				t.Fatal(err)
			}
			state.Final = "\u6267\u884c\u7ed3\u679c"
			if err := s.Execution.Finish(ctx, target, state, status, "\u6d4b\u8bd5\u539f\u56e0"); err != nil {
				t.Fatal(err)
			}
			e := agenttest.CallbackTest(t, s, d.ID)
			if e.Status != status || !e.Read || e.Answer != "\u6267\u884c\u7ed3\u679c" || e.Error != "\u6d4b\u8bd5\u539f\u56e0" {
				t.Fatalf("%+v", e)
			}
		})
	}
}

func TestDelegationQueueCancellationAndBoundary(t *testing.T) {
	for _, action := range []string{"remove", "clear", "archive", "delete", "stop", "complete_unread"} {
		t.Run(action, func(t *testing.T) {
			s := agenttest.New(t)
			ctx := context.Background()
			j, _ := agenttest.SupervisorTest(t, s)
			c := agenttest.OrdinaryTest(t, s)
			agenttest.SubmitTest(t, s, c.ID, "\u7528\u6237\u6b63\u5728\u6267\u884c", "steer")
			d := agenttest.DispatchTest(t, s, j, sessiontools.Request{ID: c.ID, Text: "\u4e3b Agent \u6392\u961f"})
			if d.TurnID != "" || d.Status != "queued" {
				t.Fatalf("default send interrupted active run: %+v", d)
			}
			q := agenttest.QueueTest(t, s, c.ID)
			if len(q.Messages) != 1 || q.Messages[0].Role != "clara" || q.Messages[0].SourceAgentID != j.Conversation {
				t.Fatalf("queue identity: %+v", q)
			}
			if _, err := s.Conversations.ChangeQueue(ctx, "one", c.ID, d.MessageID, "withdraw", q.Version); !errors.Is(err, host.ErrInvalid) {
				t.Fatalf("manager message converted into user draft: %v", err)
			}
			switch action {
			case "remove":
				if _, err := s.Conversations.ChangeQueue(ctx, "one", c.ID, d.MessageID, "remove", q.Version); err != nil {
					t.Fatal(err)
				}
			case "clear":
				if err := s.Conversations.Stop(ctx, "one", c.ID, false); err != nil {
					t.Fatal(err)
				}
				q = agenttest.QueueTest(t, s, c.ID)
				if _, err := s.Conversations.Submit(ctx, "one", c.ID, chats.SubmitInput{Text: "\u66ff\u4ee3\u4efb\u52a1", Mode: "steer", QueueAction: "clear", QueueVersion: q.Version}); err != nil {
					t.Fatal(err)
				}
			case "archive", "delete":
				if err := s.Conversations.Stop(ctx, "one", c.ID, false); err != nil {
					t.Fatal(err)
				}
				if action == "archive" {
					v := true
					if _, err := s.Conversations.Update(ctx, "one", c.ID, nil, &v, nil, false); err != nil {
						t.Fatal(err)
					}
				} else if err := s.Conversations.Delete(ctx, "one", c.ID, false); err != nil {
					t.Fatal(err)
				}
			case "stop", "complete_unread":
				if _, err := s.Conversations.ChangeQueue(ctx, "one", c.ID, d.MessageID, "steer", q.Version); err != nil {
					t.Fatal(err)
				}
				if action == "stop" {
					if err := s.Conversations.Stop(ctx, "one", c.ID, false); err != nil {
						t.Fatal(err)
					}
				} else {
					target := agenttest.NextJob(t, s, c.ID)
					state, err := s.Execution.Begin(ctx, target)
					if err != nil {
						t.Fatal(err)
					}
					if _, err := s.Execution.Complete(ctx, target, state); err != nil {
						t.Fatal(err)
					}
					agenttest.CountTest(t, 0, s.DB.ResidentEvent.Query().Where(residentevent.KindEQ("delegation")))
					agenttest.CountTest(t, 1, s.DB.Delegation.Query().Where(delegation.IDEQ(d.ID), delegation.StatusEQ("pending"), delegation.TurnIDEQ("")))
					if err := s.Conversations.PromoteQueues(ctx); err != nil {
						t.Fatal(err)
					}
					if err := s.Execution.Run(ctx, agenttest.NextJob(t, s, c.ID)); err != nil {
						t.Fatal(err)
					}
					if err := s.Conversations.PromoteQueues(ctx); err != nil {
						t.Fatal(err)
					}
					if err := s.Execution.Run(ctx, agenttest.NextJob(t, s, c.ID)); err != nil {
						t.Fatal(err)
					}
				}
			}
			e := agenttest.CallbackTest(t, s, d.ID)
			want := "canceled"
			if action == "complete_unread" {
				want = "completed"
			}
			if e.Status != want {
				t.Fatalf("callback: %+v", e)
			}
			agenttest.CountTest(t, 1, s.DB.ResidentEvent.Query().Where(residentevent.KindEQ("delegation")))
		})
	}
}

func TestManagerScopeInspectAndApproval(t *testing.T) {
	s := agenttest.New(t)
	ctx := context.Background()
	j, _ := agenttest.SupervisorTest(t, s)
	c := agenttest.OrdinaryTest(t, s)
	view, err := s.SessionTools.InspectConversation(ctx, c, 0)
	if err != nil || view.State != "idle" || view.Messages == nil || len(view.Messages) != 0 {
		t.Fatalf("empty: %+v %v", view, err)
	}
	other, err := s.Conversations.Create(ctx, "two", "\u5176\u4ed6\u8d26\u53f7", false)
	if err != nil {
		t.Fatal(err)
	}
	for _, target := range []string{other.ID, j.Conversation} {
		if _, err := s.SessionTools.Manage(ctx, j, "scope", sessiontools.Request{Action: "send", ID: target, Text: "\u4e0d\u5141\u8bb8"}); err == nil {
			t.Fatal("invalid target allowed")
		}
	}
	if err := s.Conversations.SetPlanMode(ctx, "one", c.ID, true); err != nil {
		t.Fatal(err)
	}
	agenttest.DispatchTest(t, s, j, sessiontools.Request{ID: c.ID, Text: "PLAN_TEST"})
	if err := s.Execution.Run(ctx, agenttest.NextJob(t, s, c.ID)); err != nil {
		t.Fatal(err)
	}
	c, err = s.Conversations.Get(ctx, "one", c.ID)
	if err != nil {
		t.Fatal(err)
	}
	view, err = s.SessionTools.InspectConversation(ctx, c, 0)
	if err != nil || view.PlanMessageID == "" {
		t.Fatalf("plan inspect: %+v %v", view, err)
	}
	approval := sessiontools.Request{Action: "approve_plan", ID: c.ID, MessageID: view.PlanMessageID}
	approved, err := s.SessionTools.DispatchMessage(ctx, j, "approve-call", approval)
	if err != nil {
		t.Fatal(err)
	}
	if retry, err := s.SessionTools.DispatchMessage(ctx, j, "approve-call", approval); err != nil || retry != approved {
		t.Fatalf("approval dispatch retry: %+v, %v", retry, err)
	}
	agenttest.CountTest(t, 1, s.DB.Message.Query().Where(message.KeyEQ(approved.MessageID), message.RoleEQ("clara"), message.SourceAgentIDEQ(j.Conversation)))
	if err := s.Execution.Run(ctx, agenttest.NextJob(t, s, c.ID)); err != nil {
		t.Fatal(err)
	}
	if event := agenttest.CallbackTest(t, s, approved.ID); event.Status != "completed" {
		t.Fatalf("approval: %+v", event)
	}
	archived := true
	if _, err := s.Conversations.Update(ctx, "one", c.ID, nil, &archived, nil, true); err != nil {
		t.Fatal(err)
	}
	page := agenttest.ProjectToolValue[chatsearch.ConversationSearchPage](t, agenttest.InvokeCatalog(t, s.SessionTools.Tools(j), "clara__session__list", "list", map[string]bool{"archived": true}))
	if len(page.Conversations) != 1 || page.Conversations[0].ID != c.ID {
		t.Fatalf("list archived: %+v", page)
	}
	if _, err := s.SessionTools.Manage(ctx, j, "inspect", sessiontools.Request{Action: "inspect", ID: c.ID}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.SessionTools.Manage(ctx, j, "rename", sessiontools.Request{Action: "configure", ID: c.ID, Title: "no"}); !errors.Is(err, host.ErrArchived) {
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
	s := agent.New(database, blobs, nil, demo.Fixture{}, 2, nil)
	j, state := agenttest.SupervisorTest(t, s)
	c := agenttest.OrdinaryTest(t, s)
	d := agenttest.DispatchTest(t, s, j, sessiontools.Request{ID: c.ID, Text: "\u91cd\u542f\u540e\u56de\u8c03"})
	if _, err := s.Execution.Complete(ctx, j, state); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Conversations.ControlClara(ctx, "one", j.Conversation, "pause"); err != nil {
		t.Fatal(err)
	}
	if err := s.Execution.Run(ctx, agenttest.NextJob(t, s, c.ID)); err != nil {
		t.Fatal(err)
	}
	if err := s.DB.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := store.Open(ctx, store.Config{DataRoot: root})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { reopened.Close() })
	store, err := blob.New(ctx, reopened, config.Env{DataRoot: root, BlobBackend: "localfs", MaxFileBytes: 1 << 20})
	if err != nil {
		t.Fatal(err)
	}
	s = agent.New(reopened, store, nil, demo.Fixture{}, 2, s.Log)
	if err := s.Conversations.PromoteEvents(ctx); err != nil {
		t.Fatal(err)
	}
	agenttest.CountTest(t, 1, s.DB.ResidentEvent.Query().Where(residentevent.KindEQ("delegation"), residentevent.RunIDEQ(""), residentevent.DeliveredEQ(false)))
	if _, err := s.Conversations.ControlClara(ctx, "one", j.Conversation, "restart"); err != nil {
		t.Fatal(err)
	}
	s.QuotaConcurrentTurns = 1
	busy := agenttest.OrdinaryTest(t, s)
	agenttest.SubmitTest(t, s, busy.ID, "\u5360\u7528\u914d\u989d", "steer")
	if err := s.Conversations.PromoteEvents(ctx); err != nil {
		t.Fatal(err)
	}
	agenttest.CountTest(t, 1, s.DB.ResidentEvent.Query().Where(residentevent.KindEQ("delegation"), residentevent.RunIDEQ("")))
	if err := s.Conversations.Stop(ctx, "one", busy.ID, false); err != nil {
		t.Fatal(err)
	}
	if err := s.Conversations.PromoteEvents(ctx); err != nil {
		t.Fatal(err)
	}
	if err := s.Execution.Execute(ctx, agenttest.NextJob(t, s, j.Conversation), s.Execution.StreamResident, s.Execution.CheckReply); err != nil {
		t.Fatal(err)
	}
	agenttest.CountTest(t, 1, s.DB.ResidentEvent.Query().Where(residentevent.KindEQ("delegation"), residentevent.DeliveredEQ(true)))
	if e := agenttest.CallbackTest(t, s, d.ID); e.Status != "completed" {
		t.Fatalf("%+v", e)
	}
}

func TestDelegatedQuestionYieldsSlotAndAnswerRace(t *testing.T) {
	s := agenttest.New(t)
	s.MaxTurns = 2
	s.QuotaConcurrentTurns = 1
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	j, state := agenttest.SupervisorTest(t, s)
	c := agenttest.OrdinaryTest(t, s)
	if err := s.Conversations.SetPlanMode(ctx, "one", c.ID, true); err != nil {
		t.Fatal(err)
	}
	d := agenttest.DispatchTest(t, s, j, sessiontools.Request{ID: c.ID, Text: "\u5148\u8be2\u95ee"})
	if d.Status != "queued" {
		t.Fatalf("quota should durably queue dispatch: %+v", d)
	}
	if _, err := s.Execution.Complete(ctx, j, state); err != nil {
		t.Fatal(err)
	}
	if err := s.Conversations.PromoteQueues(ctx); err != nil {
		t.Fatal(err)
	}
	target := agenttest.NextJob(t, s, c.ID)
	_, release, ok := s.Scheduler.Acquire(ctx, target.Identity)
	if !ok {
		t.Fatal("acquire target")
	}
	state, err := s.Execution.Begin(ctx, target)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Execution.Receive(ctx, target, state); err != nil {
		t.Fatal(err)
	}
	request, err := legacyQuestion(s, ctx, target, "question", []questiontool.Question{
		{ID: "choice", Text: "\u9009\u62e9", Options: []string{"\u4e00", "\u4e8c"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	s.Scheduler.Release(target.Identity, release)
	if runnable, err := runnableOrdinaryForTest(ctx, s.DB.Client); err != nil || len(runnable) != 0 {
		t.Fatalf("waiting turn was runnable: %v, %v", runnable, err)
	}
	if err := s.Conversations.PromoteEvents(ctx); err != nil {
		t.Fatal(err)
	}
	parent := agenttest.NextJob(t, s, j.Conversation)
	_, parentCancel, ok := s.Scheduler.Acquire(ctx, parent.Identity)
	if !ok {
		t.Fatal("waiting target starved supervisor")
	}
	parentState, err := s.Execution.Begin(ctx, parent)
	if err != nil {
		t.Fatal(err)
	}
	var group sync.WaitGroup
	answers := make(chan error, 2)
	for _, answer := range []string{"\u4e00", "\u4e8c"} {
		group.Go(func() {
			answers <- s.Conversations.Answer(ctx, "one", c.ID, target.Turn, request.Sequence, map[string]string{"choice": answer})
		})
	}
	group.Wait()
	close(answers)
	success := 0
	for err := range answers {
		if err == nil {
			success++
		} else if !errors.Is(err, host.ErrInvalid) {
			t.Fatal(err)
		}
	}
	if success != 1 {
		t.Fatalf("answer race accepted %d", success)
	}
	if runnable, err := runnableOrdinaryForTest(ctx, s.DB.Client); err != nil || len(runnable) != 1 || runnable[0].ID != target.Turn {
		t.Fatalf("answered turn was not runnable: %v, %v", runnable, err)
	}
	if _, cancel, ok := s.Scheduler.Acquire(ctx, target.Identity); ok {
		s.Scheduler.Release(target.Identity, cancel)
		t.Fatal("target resumed before the account slot was released")
	}
	if _, err := s.Execution.Complete(ctx, parent, parentState); err != nil {
		t.Fatal(err)
	}
	s.Scheduler.Release(parent.Identity, parentCancel)
	if _, cancel, ok := s.Scheduler.Acquire(ctx, target.Identity); ok {
		defer s.Scheduler.Release(target.Identity, cancel)
	} else {
		t.Fatal("target could not resume after the account slot was released")
	}
	if err := s.Execution.Finish(ctx, target, state, "completed", ""); err != nil {
		t.Fatal(err)
	}
}

func TestDelegationMultipleSteersAndAttachments(t *testing.T) {
	s := agenttest.New(t)
	ctx := context.Background()
	j, _ := agenttest.SupervisorTest(t, s)
	c := agenttest.OrdinaryTest(t, s)
	first := agenttest.DispatchTest(t, s, j, sessiontools.Request{ID: c.ID, Text: "first"})
	second := agenttest.DispatchTest(t, s, j, sessiontools.Request{ID: c.ID, Text: "second", Mode: "steer"})
	if first.TurnID != second.TurnID {
		t.Fatal("steer started another run")
	}
	target := agenttest.NextJob(t, s, c.ID)
	state, err := s.Execution.Begin(ctx, target)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Execution.Receive(ctx, target, state); err != nil {
		t.Fatal(err)
	}
	if err := s.DB.Message.Create().SetKey("output").SetConversationID(c.ID).SetTurnID(target.Turn).SetRole("assistant").
		SetBody("").SetAttachment(json.RawMessage(`{"path":"/result.txt","name":"result.txt"}`)).SetCreatedAt(host.Now()).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Execution.Complete(ctx, target, state); err != nil {
		t.Fatal(err)
	}
	for _, d := range []chats.DispatchReceipt{first, second} {
		if e := agenttest.CallbackTest(t, s, d.ID); len(e.Attachments) != 1 || !e.Read {
			t.Fatalf("%+v", e)
		}
	}
	agenttest.CountTest(t, 2, s.DB.ResidentEvent.Query().Where(residentevent.KindEQ("delegation")))
}

func TestDelegationQuestionRecovery(t *testing.T) {
	s := agenttest.New(t)
	ctx := context.Background()
	c := agenttest.OrdinaryTest(t, s)
	if err := s.Conversations.SetPlanMode(ctx, "one", c.ID, true); err != nil {
		t.Fatal(err)
	}
	agenttest.SubmitTest(t, s, c.ID, "ask", "steer")
	j := agenttest.NextJob(t, s, c.ID)
	state, err := s.Execution.Begin(ctx, j)
	if err != nil {
		t.Fatal(err)
	}
	input := `{"questions":[{"id":"q","text":"question"}]}`
	request, err := legacyQuestion(s, ctx, j, "ask", []questiontool.Question{{ID: "q", Text: "question"}})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Conversations.Answer(ctx, "one", c.ID, j.Turn, request.Sequence, map[string]string{"q": "answer"}); err != nil {
		t.Fatal(err)
	}
	state.Staged = []model.Message{{Role: model.MessageRoleAssistant, Content: []model.MessagePart{model.ToolCallPart{ToolCallID: "ask", ToolName: "clara__question__ask", Input: input}}}}
	if err := s.Conversations.RecoverQuestions(ctx, j, state); err != nil {
		t.Fatal(err)
	}
	if state.RecoverPending() {
		t.Fatal("answered question recovered as unknown side effect")
	}
	agenttest.CountTest(t, 1, s.DB.Event.Query().Where(event.TurnIDEQ(j.Turn), event.KindEQ("question")))
	if !strings.Contains(fmt.Sprint(state.History), "answer") {
		t.Fatal("answer not recovered")
	}
}

func TestSupervisorCreatesDelegatesAnswersAndReceivesCallback(t *testing.T) {
	s := agenttest.New(t)
	s.MaxTurns = 1
	s.QuotaConcurrentTurns = 1
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	parent, err := s.Conversations.Ensure(ctx, "one")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Conversations.Submit(ctx, "one", parent.ID, chats.SubmitInput{Text: "DELEGATION_TEST ASK"}); err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() { defer close(done); s.Workers.Run(ctx) }()
	defer func() { cancel(); <-done }()
	for {
		complete, err := s.DB.Message.Query().Where(message.ConversationIDEQ(parent.ID), message.RoleEQ("assistant"),
			message.BodyEQ("The plan for Personal Agent delegation test is waiting for review.")).Exist(ctx)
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
	agenttest.CountTest(t, 1, s.DB.Delegation.Query().Where(delegation.StatusEQ("completed")))
	agenttest.CountTest(t, 2, s.DB.ResidentEvent.Query().Where(residentevent.KindEQ("delegation"), residentevent.DeliveredEQ(true)))
	agenttest.CountTest(t, 1, s.DB.Event.Query().Where(event.KindEQ("question.answered")))
	agenttest.CountTest(t, 1, s.DB.Conversation.Query().Where(conversation.KindEQ(conversation.KindOrdinary)))
}
