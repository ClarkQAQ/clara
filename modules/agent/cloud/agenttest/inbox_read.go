package agenttest

import (
	"encoding/json"
	"testing"

	"clara/internal/selected/agent/cloud"
	"clara/internal/selected/channels/agent"
	"clara/pkg/model"
	"clara/pkg/tool"
)

func callTestInboxRead(t *testing.T, s *agent.Service, account, messageID string) tool.Result {
	t.Helper()
	input, err := json.Marshal(messaging.InboxReadInput{MessageID: messageID})
	if err != nil {
		t.Fatal(err)
	}
	result, err := s.Messages.InboxReadTool(account).Run(t.Context(), model.ToolCall{Input: string(input)})
	if err != nil {
		t.Fatal(err)
	}
	return result
}

func ReadTestInboxMessage(t *testing.T, s *agent.Service, account, messageID string) messaging.InboxReadResult {
	t.Helper()
	result := callTestInboxRead(t, s, account, messageID)
	var output messaging.InboxReadResult
	if result.IsError || json.Unmarshal([]byte(result.Content), &output) != nil {
		t.Fatalf("clara__inbox__read: %q", result.Content)
	}
	return output
}

func RequireInboxUnavailable(t *testing.T, s *agent.Service, account, messageID string) {
	t.Helper()
	result := callTestInboxRead(t, s, account, messageID)
	if !result.IsError || result.Content != "Inbox message unavailable." {
		t.Fatalf("unexpected result for unavailable message: %q", result.Content)
	}
}
