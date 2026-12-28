package openai

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"slices"
)

type fields = map[string]json.RawMessage

func stringField(raw json.RawMessage) string {
	var text string
	_ = json.Unmarshal(raw, &text)
	return text
}

// NewResponsesDecoder preserves extension events and merges indexed output into
// the terminal response. A terminal event closes the stream even without [DONE].
func NewResponsesDecoder(body io.ReadCloser) Decoder {
	return &responseDecoder{Decoder: NewEventDecoder(body)}
}

type responseDecoder struct {
	Decoder
	ResponseEvents
	event Event
	err   error
}

func (d *responseDecoder) Event() Event { return d.event }
func (d *responseDecoder) Err() error {
	if d.err != nil {
		return d.err
	}
	return d.Decoder.Err()
}

func (d *responseDecoder) Next() bool {
	if d.err != nil || d.terminal || !d.Decoder.Next() {
		return false
	}
	d.event = d.Decoder.Event()
	if bytes.Equal(d.event.Data, []byte("[DONE]")) {
		return false
	}
	var frame fields
	if d.err = json.Unmarshal(d.event.Data, &frame); d.err != nil {
		return false
	}
	if d.err = d.Observe(frame); d.err != nil {
		return false
	}
	if d.terminal {
		d.event.Type = stringField(frame["type"])
		d.event.Data, _ = json.Marshal(frame)
	}
	return true
}

// ResponseEvents validates and reassembles one Responses stream.
type ResponseEvents struct {
	done     map[int]json.RawMessage
	tools    map[int]fields
	terminal bool
}

// Observe normalizes the terminal event and fills missing output in place.
// A valid error event is returned to the caller for protocol-specific handling.
func (d *ResponseEvents) Observe(frame map[string]json.RawMessage) error {
	if d.terminal {
		return errors.New("responses: event after terminal response")
	}
	kind := stringField(frame["type"])
	switch kind {
	case "":
		if frame["error"] == nil || string(frame["error"]) == "null" {
			return errors.New("responses: missing event type")
		}
		frame["type"] = json.RawMessage(`"error"`)
		d.terminal = true
	case "error":
		d.terminal = true
	case "response.output_item.added", "response.output_item.done", "response.custom_tool_call_input.done", "response.function_call_arguments.done":
		index := len(d.done)
		if raw := frame["output_index"]; raw != nil && (json.Unmarshal(raw, &index) != nil || string(raw) == "null" || index < 0) {
			return errors.New("responses: invalid output_index")
		}
		switch kind {
		case "response.custom_tool_call_input.done", "response.function_call_arguments.done":
			if call := d.tools[index]; call != nil {
				key := "arguments"
				if kind == "response.custom_tool_call_input.done" {
					key = "input"
				}
				call[key] = frame[key]
			}
		default:
			var item fields
			if d.done[index] != nil || json.Unmarshal(frame["item"], &item) != nil || stringField(item["type"]) == "" {
				return errors.New("responses: duplicate or missing output item")
			}
			if kind == "response.output_item.added" {
				if typ := stringField(item["type"]); typ == "function_call" || typ == "custom_tool_call" {
					if d.tools == nil {
						d.tools = make(map[int]fields)
					}
					if d.tools[index] != nil {
						return errors.New("responses: duplicate tool call")
					}
					delete(item, "arguments")
					delete(item, "input")
					d.tools[index] = item
				}
				return nil
			}
			if call := d.tools[index]; call != nil {
				if err := completeTool(index, call, item); err != nil {
					return err
				}
				frame["item"], _ = json.Marshal(item)
				delete(d.tools, index)
			}
			if d.done == nil {
				d.done = make(map[int]json.RawMessage)
			}
			d.done[index] = frame["item"]
		}
	case "response.done", "response.completed", "response.incomplete", "response.failed":
		d.terminal = true
		var result fields
		if json.Unmarshal(frame["response"], &result) != nil || result == nil {
			return errors.New("responses: missing terminal response")
		}
		status := stringField(result["status"])
		if status == "" && kind != "response.done" {
			status = kind[len("response."):]
			result["status"], _ = json.Marshal(status)
		}
		if (status != "completed" && status != "incomplete" && status != "failed") || kind != "response.done" && kind != "response."+status {
			return fmt.Errorf("responses: invalid terminal status %q", status)
		}
		if result["error"] != nil && string(result["error"]) != "null" {
			status = "failed"
			result["status"] = json.RawMessage(`"failed"`)
		}
		if status != "failed" {
			if err := mergeResponseOutput(result, d.done); err != nil {
				return err
			}
		}
		if status == "completed" && len(d.tools) > 0 {
			var output []json.RawMessage
			if json.Unmarshal(result["output"], &output) != nil {
				return errors.New("responses: unfinished tool call")
			}
			for index, call := range d.tools {
				var item fields
				if index >= len(output) || json.Unmarshal(output[index], &item) != nil || item == nil {
					return errors.New("responses: unfinished tool call")
				}
				if err := completeTool(index, call, item); err != nil {
					return err
				}
				output[index], _ = json.Marshal(item)
			}
			result["output"], _ = json.Marshal(output)
		}
		frame["type"], _ = json.Marshal("response." + status)
		frame["response"], _ = json.Marshal(result)
	}
	return nil
}

func completeTool(index int, call, item fields) error {
	if stringField(item["type"]) != stringField(call["type"]) {
		return fmt.Errorf("responses: mismatched tool call at output[%d]", index)
	}
	for _, key := range []string{"id", "call_id", "name", "input", "arguments"} {
		if value := stringField(call[key]); value != "" {
			if final := stringField(item[key]); final != "" && final != value {
				return fmt.Errorf("responses: inconsistent output[%d].%s", index, key)
			}
			item[key] = call[key]
		}
	}
	return nil
}

// mergeResponseOutput fills missing terminal output from indexed output_item.done events.
// The terminal response takes precedence over fields already reported by an event.
func mergeResponseOutput(result map[string]json.RawMessage, done map[int]json.RawMessage) error {
	var output []json.RawMessage
	if raw := result["output"]; raw != nil && json.Unmarshal(raw, &output) != nil {
		return errors.New("responses: invalid terminal output")
	}
	if len(done) == 0 {
		return nil
	}
	// Some upstreams return only messages in the terminal array. Match IDs
	// before using position so omitted reasoning does not shift later items.
	positions := make(map[string]int, len(done))
	items := make(map[int]fields, len(done))
	for index, raw := range done {
		var item fields
		if index < 0 || json.Unmarshal(raw, &item) != nil || item == nil {
			return errors.New("responses: invalid output item")
		}
		if id := stringField(item["id"]); id != "" {
			if _, exists := positions[id]; exists {
				return errors.New("responses: duplicate output item id")
			}
			positions[id] = index
		}
		items[index] = item
	}
	matched := map[int]bool{}
	for index, raw := range output {
		var final fields
		if json.Unmarshal(raw, &final) != nil || final == nil {
			return errors.New("responses: invalid terminal output item")
		}
		if position, ok := positions[stringField(final["id"])]; ok {
			index = position
			if matched[index] {
				return errors.New("responses: duplicate terminal output item id")
			}
			matched[index] = true
		}
		prior := items[index]
		for _, key := range []string{"id", "type", "call_id"} {
			if a, b := stringField(prior[key]), stringField(final[key]); a != "" && b != "" && a != b {
				return fmt.Errorf("responses: inconsistent output[%d].%s", index, key)
			}
		}
		for key, value := range prior {
			if final[key] == nil || string(final[key]) == "null" {
				final[key] = value
			}
		}
		items[index] = final
	}
	output = output[:0]
	next := 0
	for _, index := range slices.Sorted(maps.Keys(items)) {
		if index != next && !matched[index] {
			return errors.New("responses: missing output item")
		}
		next = index + 1
		raw, _ := json.Marshal(items[index])
		output = append(output, raw)
	}
	result["output"], _ = json.Marshal(output)
	return nil
}
