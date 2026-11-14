package agent

import (
	"encoding/json"
	"strings"

	"clara-cloud/internal/db/query"
	"clara-code/pkg/model"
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
				answers[q.ID] = "继续"
				if len(q.Options) > 0 {
					answers[q.ID] = q.Options[0]
				}
			}
			return invoke("demo-manager-answer", "manage_conversations", manageInput{Action: "answer", ID: event.ConversationID, TurnID: event.TurnID, QuestionSequence: event.QuestionSequence, Answers: answers})
		}
		return reply("委派结果：" + event.Title + " · " + event.Status)
	}
	if strings.HasPrefix(body, "MANAGER_TOOL_TEST ") {
		var input manageInput
		if json.Unmarshal([]byte(strings.TrimPrefix(body, "MANAGER_TOOL_TEST ")), &input) != nil {
			return reply("管理测试参数无效")
		}
		if result, ok := results["demo-manager-tool"]; ok {
			return reply("管理操作回执：" + result)
		}
		return invoke("demo-manager-tool", "manage_conversations", input)
	}
	if !strings.HasPrefix(body, "DELEGATION_TEST") {
		return nil, false
	}
	if _, ok := results["demo-manager-create"]; !ok {
		return invoke("demo-manager-create", "manage_conversations", manageInput{Action: "create", Title: "主 Agent 委派测试"})
	}
	var c query.Conversation
	if json.Unmarshal([]byte(results["demo-manager-create"]), &c) != nil || c.ID == "" {
		return reply("创建失败")
	}
	questions := strings.Contains(body, "ASK")
	if _, configured := results["demo-manager-plan"]; questions && !configured {
		enabled := true
		return invoke("demo-manager-plan", "manage_conversations", manageInput{Action: "plan_mode", ID: c.ID, Enabled: &enabled})
	}
	if _, ok := results["demo-manager-send"]; !ok {
		text := "完成委派测试任务"
		if questions {
			text = "PLAN_TEST ASK"
		}
		return invoke("demo-manager-send", "manage_conversations", manageInput{Action: "send", ID: c.ID, Text: text})
	}
	return reply("已委派任务，等待执行回调。")
}
