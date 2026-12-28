package demo

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
)

const demoCallID = "call_demo"

type responsesRequest struct {
	Tools []struct{ Type, Name string }
	Input json.RawMessage
}

func (r responsesRequest) discoveryTool() string {
	var history []struct {
		Type, Role string
		CallID     string `json:"call_id"`
	}
	// Responses also allows a plain string as the first user input.
	if json.Unmarshal(r.Input, &history) == nil {
		for _, item := range slices.Backward(history) {
			if item.Role == "user" {
				break
			}
			if item.CallID == demoCallID && (item.Type == "function_call_output" || item.Type == "custom_tool_call_output") {
				return ""
			}
		}
	}
	for _, tool := range r.Tools {
		if tool.Name == "codemode" && (tool.Type == "custom" || tool.Type == "function") {
			return tool.Type
		}
	}
	return ""
}

// ResponsesUpstream demonstrates one read-only catalog query per user turn.
func ResponsesUpstream(text string) *httptest.Server {
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var request responsesRequest
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			http.Error(w, "invalid Responses request", http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		sequence := 0
		emit := func(kind string, event map[string]any) {
			event["type"], event["sequence_number"] = kind, sequence
			sequence++
			body, _ := json.Marshal(event)
			fmt.Fprintf(w, "event: %s\ndata: %s\n\n", kind, body)
		}
		response := map[string]any{"id": "resp_demo", "object": "response", "model": "demo", "created_at": 1, "status": "in_progress", "output": []any{}}
		emit("response.created", map[string]any{"response": response})

		item := map[string]any{"status": "in_progress"}
		if kind := request.discoveryTool(); kind != "" {
			const script = "return await api()"
			id, call, field, event, input := "ctc_demo", "custom_tool_call", "input", "response.custom_tool_call_input", script
			if kind == "function" {
				args, _ := json.Marshal(map[string]string{"code": script})
				id, call, field, event, input = "fc_demo", "function_call", "arguments", "response.function_call_arguments", string(args)
			}
			item["id"], item["type"], item["call_id"], item["name"], item[field] = id, call, demoCallID, "codemode", ""
			emit("response.output_item.added", map[string]any{"output_index": 0, "item": item})
			emit(event+".delta", map[string]any{"output_index": 0, "item_id": id, "delta": input})
			emit(event+".done", map[string]any{"output_index": 0, "item_id": id, field: input})
			item[field] = input
		} else {
			item["id"], item["type"], item["role"], item["content"] = "msg_demo", "message", "assistant", []any{}
			emit("response.output_item.added", map[string]any{"output_index": 0, "item": item})
			emit("response.output_text.delta", map[string]any{"output_index": 0, "item_id": "msg_demo", "content_index": 0, "delta": text})
			item["content"] = []any{map[string]any{"type": "output_text", "text": text, "annotations": []any{}}}
		}
		item["status"] = "completed"
		emit("response.output_item.done", map[string]any{"output_index": 0, "item": item})
		response["status"], response["completed_at"], response["output"] = "completed", 2, []any{item}
		response["usage"] = map[string]int{"input_tokens": 2, "output_tokens": 2, "total_tokens": 4}
		emit("response.completed", map[string]any{"response": response})
	}))
}
