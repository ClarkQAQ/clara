package agenttest

import (
	"context"

	ent "clara/ent/cloud"
	"clara/ent/cloud/event"
	"clara/ent/cloud/questionwait"
	"clara/pkg/core"
	"clara/pkg/model"
)

func PendingQuestionsForTest(ctx context.Context, client *ent.Client, conversation string) ([]*ent.Event, error) {
	return client.QuestionWait.Query().Where(questionwait.ConversationIDEQ(conversation), questionwait.ResolvedAtEQ(0)).
		QueryEvent().Order(event.ByID()).All(ctx)
}

func QuestionTestResults(call model.Call) map[string]model.ToolResultOutputContent {
	results := make(map[string]model.ToolResultOutputContent)
	for _, message := range core.NestedMessages(call.Prompt) {
		if message.Role != model.MessageRoleTool {
			continue
		}
		for _, part := range message.Content {
			if result, ok := model.AsMessagePart[model.ToolResultPart](part); ok {
				results[result.ToolCallID] = result.Output
			}
		}
	}
	return results
}
