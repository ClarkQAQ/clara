package agent

import (
	"encoding/json"
	"slices"
	"strings"

	"clara-code/pkg/model"
)

func demoCalendar(tools []model.Tool, body, channel, output string, results map[string]bool) *model.Response {
	raw, ok := strings.CutPrefix(body, "CALENDAR_TOOL_TEST ")
	if !ok {
		return nil
	}
	hasTool := func(name string) bool {
		return slices.ContainsFunc(tools, func(item model.Tool) bool { return item.GetName() == name })
	}
	invoke := func(id, name, input string) *model.Response {
		return &model.Response{Content: model.ResponseContent{
			model.ToolCallContent{ToolCallID: id, ToolName: name, Input: input},
		}, FinishReason: model.FinishReasonToolCalls}
	}
	const callID, replyID = "demo-calendar-tool", "demo-calendar-reply"
	if results[replyID] {
		return demoText("")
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
	case json.Unmarshal([]byte(raw), &input) != nil || !isCalendarTool(input.Tool) || !hasTool(input.Tool):
		message = "The calendar tool is unavailable."
	default:
		return invoke(callID, input.Tool, string(input.Input))
	}
	if hasTool("message_send") {
		if channel == "" || channel == "internal" {
			channel = "web"
		}
		data, _ := json.Marshal(SendOutput{Channel: channel, Text: message})
		return invoke(replyID, "message_send", string(data))
	}
	return demoText(message)
}
