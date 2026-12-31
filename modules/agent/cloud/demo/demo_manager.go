package demo

import (
	"encoding/json"
	"strings"

	ent "clara/ent/cloud"
	chats "clara/internal/selected/chat/cloud"
	chatlog "clara/internal/selected/chat/cloud/history"
	"clara/pkg/model"
)

func demoManagement(call model.Call) (*model.Response, bool) {
	resident := false
	for _, t := range call.ScriptTools {
		if t.GetName() == "clara__message__send" {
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
		return &model.Response{Content: model.ResponseContent{DemoToolCall(id, name, string(raw))}, FinishReason: model.FinishReasonToolCalls}, true
	}
	reply := func(text string) (*model.Response, bool) {
		if _, sent := results["demo-manager-reply"]; sent {
			return DemoText(""), true
		}
		return invoke("demo-manager-reply", "clara__message__send", chatlog.SendOutput{Channel: "web", Text: text})
	}
	body, _, eventKind := splitDemoInput(incoming)
	if eventKind == "delegation" {
		var event chats.DelegationEvent
		if json.Unmarshal([]byte(body), &event) != nil {
			return nil, false
		}
		if event.PendingPlan != nil {
			return reply("The plan for " + event.Title + " is waiting for review.")
		}
		if event.Status == "waiting_for_input" {
			if _, answered := results["demo-manager-answer"]; answered {
				return DemoText(""), true
			}
			var questions []struct {
				ID      string   `json:"id"`
				Options []string `json:"options"`
			}
			if json.Unmarshal(event.Questions, &questions) != nil {
				return DemoText(""), true
			}
			answers := map[string]string{}
			for _, q := range questions {
				answers[q.ID] = "Continue"
				if len(q.Options) > 0 {
					answers[q.ID] = q.Options[0]
				}
			}
			return invoke("demo-manager-answer", "clara__session__send", map[string]any{"id": event.ConversationID, "turn_id": event.TurnID, "question_sequence": event.QuestionSequence, "user_input": answers})
		}
		return reply("Delegation result: " + event.Title + " · " + event.Status)
	}
	if strings.HasPrefix(body, "MANAGER_TOOL_TEST ") {
		input := strings.TrimPrefix(body, "MANAGER_TOOL_TEST ")
		var fields map[string]any
		if json.Unmarshal([]byte(input), &fields) != nil {
			return reply("Invalid management test parameters")
		}
		if result, ok := results["demo-manager-tool"]; ok {
			return reply("Management operation receipt: " + result)
		}
		name, _ := fields["tool"].(string)
		delete(fields, "tool")
		return invoke("demo-manager-tool", name, fields)
	}
	if !strings.HasPrefix(body, "DELEGATION_TEST") {
		return nil, false
	}
	if _, ok := results["demo-manager-create"]; !ok {
		return invoke("demo-manager-create", "clara__session__make", map[string]any{"title": "Personal Agent delegation test"})
	}
	var c ent.Conversation
	if json.Unmarshal([]byte(results["demo-manager-create"]), &c) != nil || c.ID == "" {
		return reply("Creation failed")
	}
	questions := strings.Contains(body, "ASK")
	if _, configured := results["demo-manager-plan"]; questions && !configured {
		enabled := true
		return invoke("demo-manager-plan", "clara__session__configure", map[string]any{"id": c.ID, "plan_mode": enabled})
	}
	if _, ok := results["demo-manager-send"]; !ok {
		text := "Complete the delegation test task"
		if questions {
			text = "PLAN_TEST ASK"
		}
		return invoke("demo-manager-send", "clara__session__send", map[string]string{"id": c.ID, "text": text})
	}
	return reply("Task delegated. Waiting for the result.")
}
