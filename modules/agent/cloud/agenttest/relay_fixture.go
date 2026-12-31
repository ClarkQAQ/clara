package agenttest

import (
	"encoding/json"
	"fmt"
	"net/http"
)

func WriteRelayFixture(w http.ResponseWriter, name string, args map[string]any, reply string) {
	w.Header().Set("Content-Type", "text/event-stream")
	var item map[string]any
	if name == "" {
		item = map[string]any{"type": "message", "id": "msg_fixture", "role": "assistant",
			"content": []any{map[string]any{"type": "output_text", "text": reply}}}
	} else {
		input, _ := json.Marshal(args)
		action := FixtureToolCall("", name, string(input))
		item = map[string]any{"type": "function_call", "id": "fc_" + name,
			"call_id": name + "-fixture", "name": action.ToolCallName, "arguments": action.ToolCallInput}
	}
	raw, _ := json.Marshal(item)
	fmt.Fprintf(w, `data: {"type":"response.output_item.added","output_index":0,"item":%s}`+"\n\n", raw)
	if name == "" {
		fmt.Fprintf(w, `data: {"type":"response.output_text.delta","item_id":"msg_fixture","delta":%q}`+"\n\n", reply)
	}
	fmt.Fprintf(w, `data: {"type":"response.output_item.done","output_index":0,"item":%s}`+"\n\n", raw)
	fmt.Fprintf(w, `data: {"type":"response.completed","response":{"id":"resp_fixture","status":"completed","output":[%s]}}`+"\n\n", raw)
}
