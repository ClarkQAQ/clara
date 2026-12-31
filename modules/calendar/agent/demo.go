package reminder

import (
	"encoding/json"
	"slices"
	"strings"

	chatlog "clara/internal/selected/chat/cloud/history"
	"clara/pkg/model"
)

func Demo(DemoToolCall func(string, string, string) model.ToolCallContent, DemoText func(string) *model.Response, tools []model.Tool, body, channel, output string, results map[string]bool) *model.Response {
	raw, ok := strings.CutPrefix(body, "CALENDAR_TOOL_TEST ")
	if !ok {
		return nil
	}
	hasTool := func(name string) bool {
		return slices.ContainsFunc(tools, func(item model.Tool) bool { return item.GetName() == name })
	}
	invoke := func(id, name, input string) *model.Response {
		return &model.Response{Content: model.ResponseContent{
			DemoToolCall(id, name, input),
		}, FinishReason: model.FinishReasonToolCalls}
	}
	const callID, replyID = "demo-calendar-tool", "demo-calendar-reply"
	if results[replyID] {
		return DemoText("")
	}
	var input struct {
		Tool  string          `json:"tool"`
		Input json.RawMessage `json:"input"`
	}
	message := "The calendar operation failed."
	switch {
	case results[callID]:
		if output != "" {
			message = "The calendar operation completed."
		}
	case json.Unmarshal([]byte(raw), &input) != nil || !Contains(input.Tool) || !hasTool(input.Tool):
		message = "The calendar tool is unavailable."
	default:
		return invoke(callID, input.Tool, string(input.Input))
	}
	if hasTool("clara__message__send") {
		if channel == "" || channel == "internal" {
			channel = "web"
		}
		data, _ := json.Marshal(chatlog.SendOutput{Channel: channel, Text: message})
		return invoke(replyID, "clara__message__send", string(data))
	}
	return DemoText(message)
}
