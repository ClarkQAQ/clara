package agent

import (
	"context"
	"database/sql"
	"errors"
	"testing"
	"time"

	"clara-cloud/internal/db/query"
)

func TestTemporaryConversationMemoryIsolation(t *testing.T) {
	ctx := t.Context()
	s := testService(t)
	temporary, err := s.CreateTemporaryConversation(ctx, "one", "", "")
	if err != nil {
		t.Fatal(err)
	}
	ordinary, err := s.Create(ctx, "one", "", false)
	if err != nil {
		t.Fatal(err)
	}
	for _, item := range []query.Conversation{temporary, ordinary} {
		submitTest(t, s, item.ID, item.ID, "steer")
	}
	for _, item := range []query.Conversation{temporary, ordinary} {
		page, err := s.Recall(ctx, "one", item.ID, MessageSearch{Scope: "all"})
		if err != nil || len(page.Messages) != 1 || page.Messages[0].Owner != item.ID {
			t.Fatalf("recall from %s: %+v %v", item.ID, page, err)
		}
	}
	if err := requireSharedMemory(ctx, s.DB.Q, "one", temporary.ID); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("Clara can manage temporary conversation: %v", err)
	}
	if _, err := s.Branch(ctx, "one", temporary.ID, "", ""); !errors.Is(err, ErrTemporaryConversation) {
		t.Fatalf("branch: %v", err)
	}
	if _, err := s.SetGoal(ctx, "one", temporary.ID, "start", "goal", 0, 0); !errors.Is(err, ErrTemporaryConversation) {
		t.Fatalf("persistent goal: %v", err)
	}
}

func TestTemporaryConversationDiscardAndPrune(t *testing.T) {
	ctx := t.Context()
	s := testService(t)
	create := func(request string) query.Conversation {
		t.Helper()
		value, err := s.CreateTemporaryConversation(ctx, "one", "temporary draft title", request)
		if err != nil {
			t.Fatal(err)
		}
		return value
	}
	active := func(conversation string) context.Context {
		t.Helper()
		j := nextJob(t, s, conversation)
		run, cancel, ok := s.acquire(ctx, j)
		if !ok {
			t.Fatal("could not acquire test turn")
		}
		t.Cleanup(func() { s.release(j, cancel) })
		return run
	}
	assertRemoved := func(item query.Conversation, run context.Context) {
		t.Helper()
		if !errors.Is(run.Err(), context.Canceled) {
			t.Fatal("turn was not canceled")
		}
		if _, err := s.Get(ctx, "one", item.ID); !errors.Is(err, sql.ErrNoRows) {
			t.Fatalf("temporary still present: %v", err)
		}
		if _, err := s.DB.Q.AgentActiveRun(ctx, item.ID); !errors.Is(err, sql.ErrNoRows) {
			t.Fatalf("active run still present: %v", err)
		}
		if got := transcript(t, s, item.ID); len(got) != 0 {
			t.Fatalf("temporary transcript still present: %v", got)
		}
	}
	discarded := create("discarded")
	submitTest(t, s, discarded.ID, "discard me", "steer")
	discardedRun := active(discarded.ID)
	for range 2 {
		if err := s.DiscardTemporaryConversation(ctx, "one", discarded.ID); err != nil {
			t.Fatal(err)
		}
	}
	assertRemoved(discarded, discardedRun)
	if _, err := s.SaveTemporaryConversation(ctx, "one", discarded.ID); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("late save: %v", err)
	}
	if _, err := s.CreateTemporaryConversation(ctx, "one", "temporary draft title", "discarded"); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("late create replay: %v", err)
	}
	record, err := s.DB.Q.FindConversationCreateRequest(ctx, query.FindConversationCreateRequestParams{AccountID: "one", RequestID: "discarded"})
	if err != nil || record.Title != "" {
		t.Fatalf("temporary create title still present: %+v %v", record, err)
	}

	stale := create("stale")
	recent := create("recent")
	saved := create("saved")
	if _, err := s.SaveTemporaryConversation(ctx, "one", saved.ID); err != nil {
		t.Fatal(err)
	}
	submitTest(t, s, stale.ID, "expired", "steer")
	staleRun := active(stale.ID)
	expired := now() - (25 * time.Hour).Milliseconds()
	if _, err := s.DB.ExecContext(ctx, "UPDATE conversations SET updated_at=? WHERE id IN (?,?,?)", expired, stale.ID, recent.ID, saved.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.DB.ExecContext(ctx, "UPDATE events SET created_at=? WHERE conversation_id=?", expired, stale.ID); err != nil {
		t.Fatal(err)
	}
	if err := s.Emit(ctx, recent.ID, "", "state", "recent activity"); err != nil {
		t.Fatal(err)
	}
	if err := s.PruneTemporaryConversations(ctx); err != nil {
		t.Fatal(err)
	}
	assertRemoved(stale, staleRun)
	for _, item := range []query.Conversation{recent, saved} {
		if _, err := s.Get(ctx, "one", item.ID); err != nil {
			t.Fatalf("unexpectedly pruned %s: %v", item.ID, err)
		}
	}
}
