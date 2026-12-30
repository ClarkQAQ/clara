package agenttest

import (
	"testing"

	"clara/pkg/model"
)

func RecoveredToolExchange(t *testing.T, prompt []model.Message) (calls, ids []string, results map[string]string) {
	t.Helper()
	results = make(map[string]string)
	for _, message := range prompt {
		for _, part := range message.Content {
			if call, ok := model.AsMessagePart[model.ToolCallPart](part); ok && !call.ProviderExecuted {
				if message.Role != model.MessageRoleAssistant || call.ToolCallID == "wiki" && call.Input != `{"content":"private-wiki-arguments"}` {
					t.Errorf("invalid recovered call: %+v", call)
				}
				calls = append(calls, call.ToolCallID)
			}
			result, ok := model.AsMessagePart[model.ToolResultPart](part)
			if !ok {
				continue
			}
			if result.ProviderExecuted {
				if message.Role != model.MessageRoleAssistant || result.ToolCallID != "provider" {
					t.Errorf("provider result leaked into local tool results: %+v", result)
				}
				continue
			}
			if message.Role != model.MessageRoleTool {
				t.Errorf("invalid local tool result role: %v", message.Role)
			}
			ids = append(ids, result.ToolCallID)
			switch output := result.Output.(type) {
			case model.ToolResultOutputContentText:
				results[result.ToolCallID] = output.Text
			case model.ToolResultOutputContentError:
				results[result.ToolCallID] = output.Error.Error()
			default:
				t.Errorf("unexpected tool result: %+v", result)
			}
		}
	}
	return
}
