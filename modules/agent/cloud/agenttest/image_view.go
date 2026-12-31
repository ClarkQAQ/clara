package agenttest

import (
	"encoding/json"
	"fmt"
	"net/http"
	"testing"

	"clara/internal/selected/agent/cloud/demo"
)

const ImageViewTestName = "view"

func WriteImageViewFixtureResponse(t *testing.T, w http.ResponseWriter, completions bool, paths []string) {
	t.Helper()
	w.Header().Set("Content-Type", "text/event-stream")
	emit := func(value any) {
		raw, err := json.Marshal(value)
		if err != nil {
			t.Error(err)
			return
		}
		fmt.Fprintf(w, "data: %s\n\n", raw)
	}
	var responses []map[string]any
	var calls []map[string]any
	for i, path := range paths {
		arguments, _ := json.Marshal(map[string]string{"path": path})
		action := demo.DemoToolCall("", ImageViewTestName, string(arguments))
		if i == 1 {
			action = demo.DemoScriptCall("", fmt.Sprintf("image(await tools.view(%s))", arguments))
		}
		callID := fmt.Sprintf("call_view_%d", i)
		if completions {
			calls = append(calls, map[string]any{"index": i, "id": callID, "type": "function",
				"function": map[string]any{"name": action.ToolName, "arguments": action.Input}})
			continue
		}
		item := map[string]any{"type": "function_call", "id": "fc_" + callID,
			"call_id": callID, "name": action.ToolName, "arguments": action.Input}
		emit(map[string]any{"type": "response.output_item.added", "output_index": i, "item": item})
		emit(map[string]any{"type": "response.output_item.done", "output_index": i, "item": item})
		responses = append(responses, item)
	}
	if completions {
		delta, reason := map[string]any{"content": "Images inspected."}, "stop"
		if len(calls) > 0 {
			delta, reason = map[string]any{"tool_calls": calls}, "tool_calls"
		}
		emit(map[string]any{"id": "chatcmpl_view", "model": "fixture", "choices": []any{
			map[string]any{"index": 0, "delta": delta, "finish_reason": reason},
		}})
		fmt.Fprint(w, "data: [DONE]\n\n")
		return
	}
	if len(responses) == 0 {
		emit(map[string]any{"type": "response.output_text.delta", "item_id": "msg_view", "delta": "Images inspected."})
		responses = append(responses, map[string]any{"id": "msg_view", "type": "message", "role": "assistant",
			"content": []any{map[string]any{"type": "output_text", "text": "Images inspected."}}})
	}
	emit(map[string]any{"type": "response.completed", "response": map[string]any{
		"id": "resp_view", "object": "response", "model": "fixture", "status": "completed", "output": responses,
	}})
}
