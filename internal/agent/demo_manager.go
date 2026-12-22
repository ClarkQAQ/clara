package agent

import (
	"encoding/json"
	"strings"

	ent "clara/ent/cloud"
	"clara/pkg/model"
)

func demoManagement(call model.Call) (*model.Response, bool) {
	resident := false
	for _, t := range call.Tools {
		if t.GetName() == "manage_conversations" {
			resident = true
		}
	}
	if !resident {
		return nil, false
	}
	var incoming string
	results := map[string]string{}
	for _, message := range call.Prompt {
		if demoInput(message) {
			clear(results)
			for _, part := range message.Content {
				if text, ok := model.AsMessagePart[model.TextPart](part); ok {
					incoming = text.Text
				}
			}
		}
		if message.Role == model.MessageRoleTool {
			for _, part := range message.Content {
				if result, ok := model.AsMessagePart[model.ToolResultPart](part); ok {
					if text, ok := result.Output.(model.ToolResultOutputContentText); ok {
						results[result.ToolCallID] = text.Text
					} else {
						results[result.ToolCallID] = "error"
					}
				}
			}
		}
	}
	invoke := func(id, name string, in any) (*model.Response, bool) {
		raw, _ := json.Marshal(in)
		return &model.Response{Content: model.ResponseContent{model.ToolCallContent{ToolCallID: id, ToolName: name, Input: string(raw)}}, FinishReason: model.FinishReasonToolCalls}, true
	}
	reply := func(text string) (*model.Response, bool) {
		if _, sent := results["demo-manager-reply"]; sent {
			return demoText(""), true
		}
		return invoke("demo-manager-reply", "message_send", SendOutput{Channel: "web", Text: text})
	}
	body, _, eventKind := splitDemoInput(incoming)
	if eventKind == "delegation" {
		var event DelegationEvent
		if json.Unmarshal([]byte(body), &event) != nil {
			return nil, false
		}
		if event.PendingPlan != nil {
			return reply("The plan for " + event.Title + " is waiting for review.")
		}
		if event.Status == "waiting_for_input" {
			if _, answered := results["demo-manager-answer"]; answered {
				return demoText(""), true
			}
			var questions []struct {
				ID      string   `json:"id"`
				Options []string `json:"options"`
			}
			if json.Unmarshal(event.Questions, &questions) != nil {
				return demoText(""), true
			}
			answers := map[string]string{}
			for _, q := range questions {
				answers[q.ID] = "Continue"
				if len(q.Options) > 0 {
					answers[q.ID] = q.Options[0]
				}
			}
			return invoke("demo-manager-answer", "manage_conversations", manageInput{Action: "answer", ID: event.ConversationID, TurnID: event.TurnID, QuestionSequence: event.QuestionSequence, Answers: answers})
		}
		return reply("Delegation result: " + event.Title + " · " + event.Status)
	}
	if strings.HasPrefix(body, "MANAGER_TOOL_TEST ") {
		input := strings.TrimPrefix(body, "MANAGER_TOOL_TEST ")
		if json.Unmarshal([]byte(input), &manageInput{}) != nil {
			return reply("Invalid management test parameters")
		}
		if result, ok := results["demo-manager-tool"]; ok {
			return reply("Management operation receipt: " + result)
		}
		return &model.Response{Content: model.ResponseContent{model.ToolCallContent{
			ToolCallID: "demo-manager-tool", ToolName: "manage_conversations", Input: input,
		}}, FinishReason: model.FinishReasonToolCalls}, true
	}
	if !strings.HasPrefix(body, "DELEGATION_TEST") {
		return nil, false
	}
	if _, ok := results["demo-manager-create"]; !ok {
		return invoke("demo-manager-create", "manage_conversations", manageInput{Action: "create", Title: "Personal Agent delegation test"})
	}
	var c ent.Conversation
	if json.Unmarshal([]byte(results["demo-manager-create"]), &c) != nil || c.ID == "" {
		return reply("Creation failed")
	}
	questions := strings.Contains(body, "ASK")
	if _, configured := results["demo-manager-plan"]; questions && !configured {
		enabled := true
		return invoke("demo-manager-plan", "manage_conversations", manageInput{Action: "plan_mode", ID: c.ID, Enabled: &enabled})
	}
	if _, ok := results["demo-manager-send"]; !ok {
		text := "Complete the delegation test task"
		if questions {
			text = "PLAN_TEST ASK"
		}
		return invoke("demo-manager-send", "manage_conversations", manageInput{Action: "send", ID: c.ID, Text: text})
	}
	return reply("Task delegated. Waiting for the result.")
}
