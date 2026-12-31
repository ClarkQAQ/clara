package agenttest

import (
	"testing"

	ent "clara/ent/cloud"
	"clara/internal/selected/agent/cloud"
	heartbeat "clara/internal/selected/agent/cloud/tick"
	"clara/internal/selected/chat/cloud/host"
)

func TestAgentTickOwner(t *testing.T) (*agent.Service, *ent.Conversation, int64) {
	t.Helper()
	s := New(t)
	ctx := t.Context()
	chat, err := s.Conversations.Ensure(ctx, "one")
	if err != nil {
		t.Fatal(err)
	}
	at := host.Now()
	if err := s.Ticks.InitializeAgentTickSchedules(ctx, at); err != nil {
		t.Fatal(err)
	}
	return s, chat, at
}

func RequireTickClaim(t *testing.T, s *agent.Service, key string, at int64) *heartbeat.TickClaim {
	t.Helper()
	claim, err := s.Ticks.ClaimAgentTick(t.Context(), "one", key, at)
	if err != nil || claim == nil {
		t.Fatalf("claim %s: %v", key, err)
	}
	return claim
}
