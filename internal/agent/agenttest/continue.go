package agenttest

import (
	"testing"

	ent "clara/ent/cloud"
	"clara/internal/agent"
	"clara/internal/agent/checkpoint"
	chats "clara/internal/agent/conversation"
	"clara/internal/agent/host"
	turnstate "clara/internal/agent/turn"
	"clara/internal/relay"
)

func StartedContinueFixture(t *testing.T, s *agent.Service, j turnstate.Job) *checkpoint.State {
	t.Helper()
	state, err := s.Execution.Begin(t.Context(), j)
	if err != nil || state == nil {
		t.Fatalf("begin = %v, %v", state, err)
	}
	if inputs, err := s.Execution.Receive(t.Context(), j, state); err != nil || len(inputs) != 1 {
		t.Fatalf("receive = %v, %v", inputs, err)
	}
	return state
}

func FinishContinueFixture(t *testing.T, s *agent.Service, j turnstate.Job, state *checkpoint.State) {
	t.Helper()
	detail := host.FormatRunFailure(j.Turn, relay.Failure{Code: "upstream_stream_interrupted", Message: "Fixture stream interruption", HTTPStatus: 502})
	if err := s.Execution.Finish(t.Context(), j, state, "failed", detail); err != nil {
		t.Fatal(err)
	}
}

func ContinueTestTarget(t *testing.T, s *agent.Service, chat *ent.Conversation) (string, int64) {
	t.Helper()
	var turn string
	var sequence int64
	if err := s.DB.Read(t.Context(), func(tx *ent.Tx) error {
		current, err := tx.Conversation.Get(t.Context(), chat.ID)
		if err != nil {
			return err
		}
		turn, sequence, err = chats.ContinueTarget(t.Context(), tx, current)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	return turn, sequence
}
