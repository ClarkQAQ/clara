package agenttest

import (
	"encoding/json"
	"slices"
	"testing"

	"clara/ent/cloud/run"
	"clara/internal/selected/agent/cloud"
	turnstate "clara/internal/selected/chat/cloud/turn"
	"clara/pkg/model"
)

func NewSkipReplyCase(t *testing.T) (*agent.Service, string) {
	t.Helper()
	s := New(t)
	clara, err := s.Conversations.Ensure(t.Context(), "one")
	if err != nil {
		t.Fatal(err)
	}
	return s, clara.ID
}

func SkipReplyTestCall(t *testing.T, id, name string, args any) model.StreamPart {
	t.Helper()
	input, err := json.Marshal(args)
	if err != nil {
		t.Fatal(err)
	}
	return FixtureToolCall(id, name, string(input))
}

func SkipReplyTestStep(parts ...model.StreamPart) model.StreamResponse {
	return ResidentPartsStream(append(parts, model.StreamPart{Type: model.StreamPartTypeFinish, FinishReason: model.FinishReasonToolCalls})...)
}

func AssertSkipReplyTestComplete(t *testing.T, s *agent.Service, j turnstate.Job, language *CapturedPromptModel, calls int, wantTranscript []string) {
	t.Helper()
	finished, err := s.DB.Run.Get(t.Context(), j.Turn)
	if err != nil || finished.State != run.StateCompleted || finished.Error != "" {
		t.Fatalf("turn did not complete normally: %v, %v", finished, err)
	}
	if len(language.Calls) != calls {
		t.Fatalf("model requests = %d, want %d", len(language.Calls), calls)
	}
	if got := Transcript(t, s, j.Conversation); !slices.Equal(got, wantTranscript) {
		t.Fatalf("transcript = %v, want %v", got, wantTranscript)
	}
	if QueueTest(t, s, j.Conversation).Paused {
		t.Fatal("explicit silence paused the queue")
	}
}
