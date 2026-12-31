package conversation_test

import (
	"encoding/json"
	"testing"

	"clara/internal/selected/chat/cloud"
)

func TestSubmitInputJSONPreservesFingerprint(t *testing.T) {
	// The idempotency fingerprint hashes the exact JSON bytes before and after resolution.
	const want = `{"Text":"reply","ReplyTo":"","RequestID":"stable","Mode":"queue","QueueAction":"","QueueVersion":0,"Paths":null,"Draft":null,"Skills":null,"Selection":null}`
	for _, quote := range []string{"", "quoted question"} {
		in := conversation.SubmitInput{Text: "reply", RequestID: "stable", Mode: "queue", QuestionQuote: quote}
		raw, err := json.Marshal(in)
		if err != nil || string(raw) != want {
			t.Fatalf("fingerprint input with quote %q = %s, %v", quote, raw, err)
		}
	}
}

func TestSubmissionResultJSONExcludesDispatch(t *testing.T) {
	result := conversation.SubmissionResult{
		TurnID: "turn", MessageID: "message", Status: "queued",
		Dispatch: &conversation.DispatchReceipt{ID: "dispatch"},
	}
	raw, err := json.Marshal(result)
	if err != nil || string(raw) != `{"TurnID":"turn","MessageID":"message","Status":"queued"}` {
		t.Fatalf("submission result = %s, %v", raw, err)
	}
}
