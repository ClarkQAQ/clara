package server

import (
	"log/slog"
	"slices"
	"testing"
	"time"

	"clara-cloud/internal/agent"
	"clara-cloud/internal/auth"
	"clara-cloud/internal/config"
	"clara-cloud/internal/db"
	v1 "clara-cloud/internal/rpc/clara/v1"
)

func TestContextOperationsFollowTimelinePages(t *testing.T) {
	ctx := t.Context()
	database, err := db.Open(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	accounts := auth.Service{DB: database, Config: config.Env{Registration: true, SessionTTL: time.Hour}}
	owner, err := accounts.Register(ctx, "owner@context-operations.test", "context-operations-password")
	if err != nil {
		t.Fatal(err)
	}
	token, err := accounts.Issue(ctx, owner.ID)
	if err != nil {
		t.Fatal(err)
	}
	agents := agent.New(database, nil, nil, nil, 1, slog.Default())
	app := Server{Auth: accounts, Agents: agents, Log: slog.Default()}
	chat, err := agents.Create(ctx, owner.ID, "分页", false)
	if err != nil {
		t.Fatal(err)
	}
	clara, err := agents.Clara.Ensure(ctx, owner.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := agents.DB.ExecContext(ctx, `WITH RECURSIVE history(n) AS (SELECT 1 UNION ALL SELECT n + 1 FROM history WHERE n < 502)
		INSERT INTO messages(id,conversation_id,turn_id,role,body,created_at) SELECT 'message-' || n,?,'','user','历史消息',n FROM history`, chat.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := agents.DB.ExecContext(ctx, `INSERT INTO context_operations(id,conversation_id,action,state,after_message_sequence,started_at,finished_at) VALUES
		('initial',?,'fold','failed',0,1,2), ('early-1',?,'compress','completed',2,3,4), ('early-2',?,'fold','completed',2,5,6),
		('boundary',?,'fold','completed',3,7,8), ('recent',?,'compress','completed',502,9,10), ('clara-live',?,'compress','running',0,11,0)`,
		chat.ID, chat.ID, chat.ID, chat.ID, chat.ID, clara.ID); err != nil {
		t.Fatal(err)
	}
	read := func(before int64) *v1.GetTimelineResponse {
		t.Helper()
		value, err := app.GetTimeline(ctx, preferenceRequest(&v1.GetTimelineRequest{Id: chat.ID, Before: before}, token))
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
	if len(latest.Messages) != 500 || !latest.HasOlder || !slices.Equal(ids(latest.ContextOperations), []string{"boundary", "recent"}) {
		t.Fatalf("latest timeline: %d messages, operations %v", len(latest.Messages), ids(latest.ContextOperations))
	}
	early := read(latest.Messages[0].Sequence)
	if len(early.Messages) != 2 || early.HasOlder || !slices.Equal(ids(early.ContextOperations), []string{"initial", "early-1", "early-2"}) {
		t.Fatalf("older timeline: %d messages, operations %v", len(early.Messages), ids(early.ContextOperations))
	}
	resident, err := app.GetClaraTimeline(ctx, preferenceRequest(&v1.GetClaraTimelineRequest{Id: clara.ID}, token))
	if err != nil {
		t.Fatal(err)
	}
	if operations := resident.Msg.ContextOperations; !slices.Equal(ids(operations), []string{"clara-live"}) || operations[0].State != "running" || operations[0].StartedAt != 11 {
		t.Fatalf("Clara timeline operations: %v", operations)
	}
}
