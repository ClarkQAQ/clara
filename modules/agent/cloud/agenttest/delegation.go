package agenttest

import (
	"context"
	"encoding/json"
	"testing"

	ent "clara/ent/cloud"
	sessiontools "clara/internal/selected/agent/agent/session"
	"clara/internal/selected/agent/cloud"
	chats "clara/internal/selected/chat/cloud"
	"clara/internal/selected/chat/cloud/checkpoint"
	turnstate "clara/internal/selected/chat/cloud/turn"
	"clara/pkg/util/id"
)

func SupervisorTest(t *testing.T, s *agent.Service) (turnstate.Job, *checkpoint.State) {
	t.Helper()
	ctx := context.Background()
	c, err := s.Conversations.Ensure(ctx, "one")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Conversations.Enqueue(ctx, "one", c.ID, "tick", "delegate", id.New("tick")); err != nil {
		t.Fatal(err)
	}
	j := NextJob(t, s, c.ID)
	state, err := s.Execution.Begin(ctx, j)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Execution.Receive(ctx, j, state); err != nil {
		t.Fatal(err)
	}
	return j, state
}

func OrdinaryTest(t *testing.T, s *agent.Service) *ent.Conversation {
	t.Helper()
	c, err := s.Conversations.Create(context.Background(), "one", "\u76ee\u6807\u5bf9\u8bdd", false)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func DispatchTest(t *testing.T, s *agent.Service, j turnstate.Job, in sessiontools.Request) chats.DispatchReceipt {
	t.Helper()
	if in.Action == "" {
		in.Action = "send"
	}
	receipt, err := s.SessionTools.DispatchMessage(context.Background(), j, id.New("call"), in)
	if err != nil {
		t.Fatal(err)
	}
	return receipt
}

func CallbackTest(t *testing.T, s *agent.Service, id string) chats.DelegationEvent {
	t.Helper()
	row, err := s.DB.Delegation.Get(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	var event chats.DelegationEvent
	raw := row.Result
	if err := json.Unmarshal([]byte(raw), &event); err != nil {
		t.Fatalf("callback %q: %v", raw, err)
	}
	return event
}

func CountTest(t *testing.T, want int, query interface {
	Count(context.Context) (int, error)
}) {
	t.Helper()
	got, err := query.Count(t.Context())
	if err != nil || got != want {
		t.Fatalf("%T: got %d want %d: %v", query, got, want, err)
	}
}
