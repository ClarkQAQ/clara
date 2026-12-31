package server

import (
	"fmt"
	"log/slog"
	"testing"

	"clara/internal/config"
	v1 "clara/internal/rpc/cloud/v1"
	auth "clara/internal/selected/account/cloud"
	agent "clara/internal/selected/agent/cloud"
	store "clara/internal/store/cloud"
	"clara/pkg/appwire"
	"connectrpc.com/connect"
)

func TestTaskHistoryScopeAndPaging(t *testing.T) {
	forEachServerDatabase(t, func(t *testing.T, database *store.Store) {
		ctx := t.Context()
		accounts := auth.Service{DB: database, Config: config.Env{Registration: true}}
		owner := seedServerAccount(t, ctx, database, "tasks@example.test", false)
		other := seedServerAccount(t, ctx, database, "other@example.test", false)
		token, err := accounts.Issue(ctx, owner.ID)
		if err != nil {
			t.Fatal(err)
		}
		agents := agent.New(database, nil, nil, nil, 1, slog.Default())
		app := Server{Context: Context{Auth: accounts, Agents: agents.Services, Log: slog.Default()}}
		chat, err := agents.Conversations.Create(ctx, owner.ID, "tasks", false)
		if err != nil {
			t.Fatal(err)
		}
		add := func(id, body string) {
			database.Event.Create().SetConversationID(chat.ID).SetTurnID("turn").SetTaskID(id).SetKind("team.detail").SetBody(body).SetCreatedAt(1).ExecX(ctx)
		}
		for i := range appwire.TaskPageSize + 1 {
			add("child", fmt.Sprint(i))
		}
		add("sibling", "unrelated")
		get := func(before, after int64) *v1.GetTaskHistoryResponse {
			t.Helper()
			resp, err := app.endpoints().GetTaskHistory(ctx, preferenceRequest(&v1.GetTaskHistoryRequest{Id: chat.ID, TaskId: "child", Before: before, After: after}, token))
			if err != nil {
				t.Fatal(err)
			}
			return resp.Msg
		}
		latest := get(0, 0)
		if !latest.More || len(latest.Events) != appwire.TaskPageSize || latest.Events[0].Text != "1" {
			t.Fatalf("latest: %v", latest)
		}
		first := get(latest.Events[0].Sequence, 0)
		if first.More || len(first.Events) != 1 || first.Events[0].Text != "0" {
			t.Fatalf("first: %v", first)
		}
		next := get(0, first.Events[0].Sequence)
		if next.More || len(next.Events) != appwire.TaskPageSize || next.Events[0].Text != "1" {
			t.Fatalf("forward: %v", next)
		}
		_, err = app.endpoints().GetTaskHistory(ctx, preferenceRequest(&v1.GetTaskHistoryRequest{Id: chat.ID, TaskId: "child", After: 1, Before: 2}, token))
		if connect.CodeOf(err) != connect.CodeInvalidArgument {
			t.Fatalf("conflicting cursors: %v", err)
		}
		foreign, err := accounts.Issue(ctx, other.ID)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = app.endpoints().GetTaskHistory(ctx, preferenceRequest(&v1.GetTaskHistoryRequest{Id: chat.ID, TaskId: "child"}, foreign)); err == nil {
			t.Fatal("another account could read the task")
		}
	})
}
