package server

import (
	"log/slog"
	"slices"
	"testing"

	"clara/ent/cloud/contextoperation"
	"clara/internal/config"
	v1 "clara/internal/rpc/cloud/v1"
	auth "clara/internal/selected/account/cloud"
	agent "clara/internal/selected/agent/cloud"
	"clara/internal/selected/chat/cloud/api"
	"clara/internal/testutil"
	"clara/internal/testutil/billingfixture"
)

func TestContextOperationsFollowTimelinePages(t *testing.T) {
	ctx := t.Context()
	database, err := testutil.Open(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	billingfixture.Enable(t, database, 0)
	accounts := auth.Service{DB: database, Config: config.Env{Registration: true}}
	owner := seedServerAccount(t, ctx, database, "owner@context-operations.test", false)
	token, err := accounts.Issue(ctx, owner.ID)
	if err != nil {
		t.Fatal(err)
	}
	agents := agent.New(database, nil, nil, nil, 1, slog.Default())
	app := Server{Context: Context{Auth: accounts, Agents: agents.Services, Log: slog.Default()}}
	chat, err := agents.Conversations.Create(ctx, owner.ID, "\u5206\u9875", false)
	if err != nil {
		t.Fatal(err)
	}
	clara, err := agents.Conversations.Ensure(ctx, owner.ID)
	if err != nil {
		t.Fatal(err)
	}
	const messageCount = chatapi.TimelinePageSize + 2
	seedUserMessages(t, ctx, database.Message, chat.ID, "message-", "\u5386\u53f2\u6d88\u606f", messageCount, 0)
	for _, operation := range []struct {
		key, id              string
		action               contextoperation.Action
		state                contextoperation.State
		after, start, finish int64
	}{
		{"initial", chat.ID, contextoperation.ActionFold, contextoperation.StateFailed, 0, 1, 2},
		{"early-1", chat.ID, contextoperation.ActionCompress, contextoperation.StateCompleted, 2, 3, 4},
		{"early-2", chat.ID, contextoperation.ActionFold, contextoperation.StateCompleted, 2, 5, 6},
		{"boundary", chat.ID, contextoperation.ActionFold, contextoperation.StateCompleted, 3, 7, 8},
		{"recent", chat.ID, contextoperation.ActionCompress, contextoperation.StateCompleted, messageCount, 9, 10},
		{"clara-live", clara.ID, contextoperation.ActionCompress, contextoperation.StateRunning, 0, 11, 0},
	} {
		if err := database.ContextOperation.Create().SetKey(operation.key).SetConversationID(operation.id).
			SetAction(operation.action).SetState(operation.state).SetAfterMessageSequence(operation.after).
			SetStartedAt(operation.start).SetFinishedAt(operation.finish).Exec(ctx); err != nil {
			t.Fatal(err)
		}
	}
	read := func(before int64) *v1.GetTimelineResponse {
		t.Helper()
		value, err := app.endpoints().GetTimeline(ctx, preferenceRequest(&v1.GetTimelineRequest{Id: chat.ID, Before: before}, token))
		if err != nil {
			t.Fatal(err)
		}
		return value.Msg
	}
	ids := func(operations []*v1.ContextOperation) []string {
		var result []string
		for _, operation := range operations {
			result = append(result, operation.Id)
		}
		return result
	}
	latest := read(0)
	if len(latest.Messages) != chatapi.TimelinePageSize || !latest.HasOlder || !slices.Equal(ids(latest.ContextOperations), []string{"boundary", "recent"}) {
		t.Fatalf("latest timeline: %d messages, operations %v", len(latest.Messages), ids(latest.ContextOperations))
	}
	early := read(latest.Messages[0].Sequence)
	if len(early.Messages) != 2 || early.HasOlder || !slices.Equal(ids(early.ContextOperations), []string{"initial", "early-1", "early-2"}) {
		t.Fatalf("older timeline: %d messages, operations %v", len(early.Messages), ids(early.ContextOperations))
	}
	resident, err := app.endpoints().GetClaraTimeline(ctx, preferenceRequest(&v1.GetClaraTimelineRequest{Id: clara.ID}, token))
	if err != nil {
		t.Fatal(err)
	}
	if operations := resident.Msg.ContextOperations; !slices.Equal(ids(operations), []string{"clara-live"}) || operations[0].State != "running" || operations[0].StartedAt != 11 {
		t.Fatalf("Clara timeline operations: %v", operations)
	}
}
