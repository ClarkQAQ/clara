package agenttest

import (
	"testing"

	"clara/internal/selected/agent/cloud"
	chatlog "clara/internal/selected/chat/cloud/history"
)

func SaveTestProposal(t *testing.T, s *agent.Service, conversation, markdown string) string {
	t.Helper()
	ctx := t.Context()
	if err := s.Conversations.SetPlanMode(ctx, "one", conversation, true); err != nil {
		t.Fatal(err)
	}
	turn, err := s.Conversations.Send(ctx, "one", conversation, "Plan the fixture", "", "", "user")
	if err != nil {
		t.Fatal(err)
	}
	j := NextJob(t, s, conversation)
	state, err := s.Execution.Begin(ctx, j)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Execution.Receive(ctx, j, state); err != nil {
		t.Fatal(err)
	}
	state.Final = "<proposed_plan>\n" + markdown + "\n</proposed_plan>"
	if err := s.Execution.Finish(ctx, j, state, "completed", ""); err != nil {
		t.Fatal(err)
	}
	return chatlog.AnswerMessageKey(turn)
}
