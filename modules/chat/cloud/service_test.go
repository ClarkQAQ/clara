package conversation_test

import (
	"bytes"
	"context"
	"errors"
	"log"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	ent "clara/ent/cloud"
	"clara/ent/cloud/residentagent"
	"clara/ent/cloud/residentevent"
	"clara/internal/selected/agent/cloud/agenttest"
	automations "clara/internal/selected/automation/cloud"
	chats "clara/internal/selected/chat/cloud"
	chatlog "clara/internal/selected/chat/cloud/history"
	"clara/internal/selected/chat/cloud/host"
	chatsearch "clara/internal/selected/chat/cloud/search"
	turnstate "clara/internal/selected/chat/cloud/turn"
	"clara/pkg/model"
)

func TestIdlePollsSuppressQueryLogs(t *testing.T) {
	var output bytes.Buffer
	previousLogger, previousWriter, previousFlags := slog.Default(), log.Writer(), log.Flags()
	slog.SetDefault(slog.New(slog.NewTextHandler(&output, &slog.HandlerOptions{Level: slog.LevelDebug})))
	t.Cleanup(func() {
		slog.SetDefault(previousLogger)
		log.SetOutput(previousWriter)
		log.SetFlags(previousFlags)
	})

	s := agenttest.New(t)
	output.Reset()
	ctx := t.Context()
	if err := s.Workers.Dispatch(ctx); err != nil {
		t.Fatal(err)
	}
	if err := s.Workers.DispatchResident(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Titles.NextConversationTitleJob(ctx); !ent.IsNotFound(err) {
		t.Fatalf("expected an empty title queue, got %v", err)
	}
	if err := s.Automation.TickAutomations(ctx); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(output.String(), "component=ent") {
		t.Errorf("unexpected Ent logs during idle polling:\n%s", output.String())
	}

	output.Reset()
	if _, err := s.DB.Run.Query().All(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := s.DB.ResidentAgent.Query().All(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := s.DB.Conversation.Query().All(ctx); err != nil {
		t.Fatal(err)
	}
	logs := output.String()
	for _, table := range []string{"`runs`", "`resident_agents`", "`conversations`"} {
		if !strings.Contains(logs, " FROM "+table) {
			t.Errorf("expected a query log for %s outside polling", table)
		}
	}
}

func TestAccountClaraAndArchivedSearch(t *testing.T) {
	s := agenttest.New(t)
	ctx := context.Background()
	var group sync.WaitGroup
	ids := make(chan string, 8)
	for range 8 {
		group.Go(func() {
			value, err := s.Conversations.Create(ctx, "one", "", true)
			if err != nil {
				t.Error(err)
				return
			}
			ids <- value.ID
		})
	}
	group.Wait()
	close(ids)
	var first string
	for value := range ids {
		if first != "" && first != value {
			t.Fatalf("multiple Clara identities")
		}
		first = value
	}
	c, err := s.Conversations.Create(ctx, "one", "", false)
	if err != nil {
		t.Fatal(err)
	}
	turn, err := s.Conversations.Send(ctx, "one", c.ID, "private needle", "", "test", "clara")
	if err != nil {
		t.Fatal(err)
	}
	if other, err := s.Conversations.Send(ctx, "one", c.ID, "private needle", "", "test", "clara"); err != nil || turn != other {
		t.Fatalf("idempotency: %s, %v", other, err)
	}
	if _, err := s.Conversations.Send(ctx, "two", c.ID, "intrusion", "", "", "clara"); err == nil {
		t.Fatal("cross account send accepted")
	}
	if err := s.Conversations.Stop(ctx, "one", c.ID, true); err != nil {
		t.Fatal(err)
	}
	archived := true
	if _, err := s.Conversations.Update(ctx, "one", c.ID, nil, &archived, nil, true); err != nil {
		t.Fatal(err)
	}
	hits, _, err := s.Search.Messages(ctx, "one", chatsearch.ConversationSearch{Query: "needle"})
	if err != nil || len(hits) != 1 {
		t.Fatalf("archived search: %v %v", hits, err)
	}
	if hits, _, err := s.Search.Messages(ctx, "two", chatsearch.ConversationSearch{Query: "needle"}); err != nil || len(hits) != 0 {
		t.Fatalf("cross account search: %v %v", hits, err)
	}
	if err := s.Conversations.Delete(ctx, "one", c.ID, true); !errors.Is(err, host.ErrArchived) {
		t.Fatalf("archive delete: %v", err)
	}
	archived = false
	if _, err := s.Conversations.Update(ctx, "one", c.ID, nil, &archived, nil, true); err != nil {
		t.Fatal(err)
	}
	if err := s.Conversations.Delete(ctx, "one", c.ID, true); err != nil {
		t.Fatal(err)
	}
	if hits, _, err := s.Search.Messages(ctx, "one", chatsearch.ConversationSearch{Query: "needle"}); err != nil || len(hits) != 0 {
		t.Fatalf("deleted search: %v %v", hits, err)
	}
}

func TestResumeSameTurn(t *testing.T) {
	s := agenttest.New(t)
	ctx := context.Background()
	c, err := s.Conversations.Create(ctx, "one", "", false)
	if err != nil {
		t.Fatal(err)
	}
	request, cancel := context.WithCancel(ctx)
	turn, err := s.Conversations.Send(request, "one", c.ID, "continue after request is gone", "", "test", "user")
	if err != nil {
		t.Fatal(err)
	}
	cancel()
	j := turnstate.Job{
		Identity: turnstate.Identity{Turn: turn, Conversation: c.ID, Account: "one", Kind: "ordinary"},
		Cwd:      "local:///",
	}
	state, err := s.Execution.Begin(ctx, j)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Execution.Receive(ctx, j, state); err != nil {
		t.Fatal(err)
	}
	worker, stop := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() { defer close(done); s.Workers.Run(worker) }()
	defer func() { stop(); <-done }()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		saved, err := s.DB.Run.Get(ctx, turn)
		if err != nil {
			t.Fatal(err)
		}
		status := string(saved.State)
		if status == "completed" {
			answer, err := chatlog.ReplyMessage(ctx, s.DB.Client, c.ID, chatlog.AnswerMessageKey(turn))
			if err != nil {
				t.Fatal(err)
			}
			body := answer.Body
			if !strings.Contains(body, "continue after request is gone") {
				t.Fatal(body)
			}
			return
		}
		if status == "failed" {
			t.Fatal("turn failed")
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("turn did not finish")
}

func TestUncertainToolNeverReplayed(t *testing.T) {
	s := agenttest.New(t)
	ctx := context.Background()
	c, err := s.Conversations.Create(ctx, "one", "", false)
	if err != nil {
		t.Fatal(err)
	}
	turn, err := s.Conversations.Send(ctx, "one", c.ID, "operate", "", "test", "user")
	if err != nil {
		t.Fatal(err)
	}
	j := turnstate.Job{
		Identity: turnstate.Identity{Turn: turn, Conversation: c.ID, Account: "one", Kind: "ordinary"},
		Cwd:      "local:///",
	}
	state, err := s.Execution.Begin(ctx, j)
	if err != nil {
		t.Fatal(err)
	}
	state.Staged = []model.Message{{Role: model.MessageRoleAssistant, Content: []model.MessagePart{
		model.ToolCallPart{ToolCallID: "remote", ToolName: "exec_command", Input: `{"cmd":"unknown"}`},
	}}}
	state.Effects = map[string]bool{"remote": true}
	if err := s.Checkpoint.Save(ctx, j, state); err != nil {
		t.Fatal(err)
	}
	if err := s.Execution.Run(ctx, j); err != nil {
		t.Fatal(err)
	}
	saved, err := s.DB.Run.Get(ctx, turn)
	if err != nil {
		t.Fatal(err)
	}
	status := string(saved.State)
	if status != "interrupted" {
		t.Fatalf("state %s", status)
	}
}

func TestAutomationQueuesOneClaraInput(t *testing.T) {
	s := agenttest.New(t)
	ctx := context.Background()
	item, err := s.Automation.Put(ctx, "one", automations.Automation{Title: "Task", Expression: "* * * * *", Prompt: "automation fixture", Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.DB.Automation.UpdateOneID(item.ID).SetNextAt(1).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := s.Automation.TickAutomations(ctx); err != nil {
			t.Fatal(err)
		}
	}
	count, err := s.DB.ResidentEvent.Query().Where(residentevent.KindEQ("automation"),
		residentevent.HasAgentWith(residentagent.AccountIDEQ("one"))).Count(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if count != 1 {
		t.Fatalf("scheduled %d inputs", count)
	}
}

func TestClaraLifecycleAndModelSnapshot(t *testing.T) {
	s := agenttest.New(t)
	ctx := context.Background()
	c, err := s.Conversations.Create(ctx, "one", "", true)
	if err != nil {
		t.Fatal(err)
	}
	control := func(action string) error {
		_, err := s.Conversations.ControlClara(ctx, "one", c.ID, action)
		return err
	}
	send := func(input string) turnstate.Job {
		t.Helper()
		turn, err := s.Conversations.Send(ctx, "one", c.ID, input, "", input, "user")
		if err != nil {
			t.Fatal(err)
		}
		return turnstate.Job{
			Identity: turnstate.Identity{Turn: turn, Conversation: c.ID, Account: "one", Kind: "clara"},
			Cwd:      "local:///",
		}
	}
	modelA, modelB, effort := "model-a", "model-b", "high"
	if _, err := s.Conversations.SetPresentation(ctx, "one", c.ID, chats.Presentation{ModelAlias: &modelA, Effort: &effort}); err != nil {
		t.Fatal(err)
	}
	j := send("pre-reset history")
	state, err := s.Execution.Begin(ctx, j)
	if err != nil || state == nil {
		t.Fatalf("begin: %v, %v", state, err)
	}
	if _, err := s.Execution.Receive(ctx, j, state); err != nil {
		t.Fatal(err)
	}
	state.Staged = []model.Message{{Role: model.MessageRoleAssistant, Content: []model.MessagePart{
		model.ToolCallPart{ToolCallID: "remote", ToolName: "exec_command", Input: "{}"},
	}}}
	state.Effects = map[string]bool{"remote": true}
	if err := s.Checkpoint.Save(ctx, j, state); err != nil {
		t.Fatal(err)
	}
	if err := control("pause"); err != nil {
		t.Fatal(err)
	}
	if err := control("reset"); !errors.Is(err, host.ErrConfirmation) {
		t.Fatalf("reset should require confirmation, got %v", err)
	}
	queued := send("received while paused")
	if _, err := s.Conversations.SetPresentation(ctx, "one", c.ID, chats.Presentation{ModelAlias: &modelB}); err != nil {
		t.Fatal(err)
	}
	stored, err := s.DB.Run.Get(ctx, queued.Turn)
	if err != nil {
		t.Fatal(err)
	}
	savedModel, savedEffort := stored.ModelAlias, stored.ReasoningEffort
	if savedModel != modelA || savedEffort != effort {
		t.Fatalf("changed queued model to %s (%s)", savedModel, savedEffort)
	}
	if err := control("reset"); !errors.Is(err, host.ErrBusy) {
		t.Fatalf("reset should refuse queued turns, got %v", err)
	}
	if state, err := s.Execution.Begin(ctx, queued); err != nil || state != nil {
		t.Fatalf("paused queue ran: %v, %v", state, err)
	}
	if err := control("restart"); err != nil {
		t.Fatal(err)
	}
	if state, err := s.Execution.Begin(ctx, queued); err != nil || state != nil {
		t.Fatalf("queue ran before confirming unknown operation: %v, %v", state, err)
	}
	if err := s.Conversations.ConfirmInterrupted(ctx, "one", c.ID, j.Turn); err != nil {
		t.Fatal(err)
	}
	if err := s.Execution.Run(ctx, queued); err != nil {
		t.Fatal(err)
	}
	if err := control("reset"); err != nil {
		t.Fatal(err)
	}
	hits, _, err := s.Search.Messages(ctx, "one", chatsearch.ConversationSearch{Query: "pre-reset history"})
	if err != nil || len(hits) == 0 {
		t.Fatalf("reset removed searchable history: %v, %v", hits, err)
	}
	next := send("new context")
	state, err = s.Execution.Begin(ctx, next)
	if err != nil || state == nil || len(state.History) != 0 {
		t.Fatalf("old context remained after reset: %v, %v", state, err)
	}
	stored, err = s.DB.Run.Get(ctx, next.Turn)
	if err != nil || stored.ModelAlias != modelB {
		t.Fatalf("new turn model: %v, %v", stored, err)
	}
}
