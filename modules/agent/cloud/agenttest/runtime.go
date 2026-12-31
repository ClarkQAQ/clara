package agenttest

import (
	"clara/internal/selected/agent/cloud/demo"
	"clara/pkg/model"
)

func ResidentTextStream(text string) model.StreamResponse {
	finish := model.StreamPart{Type: model.StreamPartTypeFinish, FinishReason: model.FinishReasonStop}
	if text == "" {
		return ResidentPartsStream(finish)
	}
	return ResidentPartsStream(
		model.StreamPart{Type: model.StreamPartTypeTextStart, ID: "text"},
		model.StreamPart{Type: model.StreamPartTypeTextDelta, ID: "text", Delta: text},
		model.StreamPart{Type: model.StreamPartTypeTextEnd, ID: "text"},
		finish,
	)
}

func FixtureToolCall(id, name, input string) model.StreamPart {
	var call model.ToolCallContent
	switch name {
	case "codemode", "handoff":
		call = model.ToolCallContent{ToolCallID: id, ToolName: name, Input: input}
	default:
		call = demo.DemoToolCall(id, name, input)
	}
	return model.StreamPart{Type: model.StreamPartTypeToolCall, ID: id, ToolCallName: call.ToolName, ToolCallInput: call.Input}
}

func ResidentPartsStream(parts ...model.StreamPart) model.StreamResponse {
	return func(yield func(model.StreamPart) bool) {
		for _, part := range parts {
			if !yield(part) {
				return
			}
		}
	}
}
