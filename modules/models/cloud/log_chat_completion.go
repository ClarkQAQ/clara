package relay

import (
	"bytes"
	"encoding/json"
	"maps"
	"slices"
	"strings"

	"clara/internal/selected/observability/cloud"
)

type chatLogFields map[string]any

type chatLogText struct{ strings.Builder }

func (text *chatLogText) MarshalJSON() ([]byte, error) {
	return json.Marshal(text.String())
}

type chatLogChoice struct {
	fields  chatLogFields
	message chatLogFields
	tools   map[int]chatLogFields
}

type chatLogCompletion struct {
	limit, size int
	tooLarge    bool
	invalid     bool
	fields      chatLogFields
	choices     map[int]*chatLogChoice
	usage       json.RawMessage
	usageLarge  bool
}

func newChatLogCompletion(limit int) *chatLogCompletion {
	return &chatLogCompletion{limit: limit, fields: make(chatLogFields), choices: make(map[int]*chatLogChoice)}
}

func (c *chatLogCompletion) observe(frame map[string]json.RawMessage) {
	if c.tooLarge || c.invalid {
		return
	}
	defer func() {
		if c.tooLarge || c.invalid {
			c.fields, c.choices, c.usage = nil, nil, nil
		}
	}()
	for key, raw := range frame {
		switch key {
		case "object", "choices", "usage":
		default:
			c.snapshot(c.fields, key, raw)
		}
	}
	if usage := frame["usage"]; len(usage) > 0 && !isChatLogNull(usage) {
		c.usage = compactChatLogJSON(usage)
		c.usageLarge = len(c.usage) > c.limit-c.size
		if c.usageLarge {
			c.usage = nil
		}
	}
	if len(frame["choices"]) == 0 {
		return
	}
	var choices []map[string]json.RawMessage
	if json.Unmarshal(frame["choices"], &choices) != nil {
		c.invalid = true
		return
	}
	for _, chunk := range choices {
		index, ok := chatLogIndex(chunk)
		if !ok {
			c.invalid = true
			return
		}
		choice := c.choices[index]
		if choice == nil {
			if !c.retain(len(`{"index":0,"message":{}}`)) {
				return
			}
			choice = &chatLogChoice{fields: chatLogFields{"index": index}, message: make(chatLogFields)}
			c.choices[index] = choice
		}
		for key, raw := range chunk {
			switch key {
			case "index":
			case "delta":
				c.mergeMessage(choice, raw)
			case "finish_reason":
				var reason string
				if json.Unmarshal(raw, &reason) != nil {
					c.invalid = true
					return
				}
				if reason != "" {
					c.snapshot(choice.fields, key, raw)
				}
			case "logprobs":
				c.mergeObject(choice.fields, key, raw, "content", "refusal")
			default:
				c.snapshot(choice.fields, key, raw)
			}
		}
	}
}

func chatLogIndex(fields map[string]json.RawMessage) (int, bool) {
	var index int
	if raw := fields["index"]; raw != nil && (isChatLogNull(raw) || json.Unmarshal(raw, &index) != nil) {
		return 0, false
	}
	return index, fields != nil && index >= 0
}

func (c *chatLogCompletion) mergeMessage(choice *chatLogChoice, raw json.RawMessage) {
	var delta map[string]json.RawMessage
	if json.Unmarshal(raw, &delta) != nil {
		c.invalid = true
		return
	}
	for key, value := range delta {
		switch key {
		case "content", "refusal", "reasoning", "reasoning_content", "reasoning_details", "annotations":
			c.fragment(choice.message, key, value)
		case "function_call":
			c.mergeObject(choice.message, key, value, "name", "arguments")
		case "audio":
			c.mergeObject(choice.message, key, value, "data", "transcript")
		case "tool_calls":
			c.mergeTools(choice, value)
		default:
			c.snapshot(choice.message, key, value)
		}
	}
}

func (c *chatLogCompletion) mergeTools(choice *chatLogChoice, raw json.RawMessage) {
	var tools []map[string]json.RawMessage
	if json.Unmarshal(raw, &tools) != nil {
		c.invalid = true
		return
	}
	for _, delta := range tools {
		index, ok := chatLogIndex(delta)
		if !ok {
			c.invalid = true
			return
		}
		if choice.tools == nil {
			choice.tools = make(map[int]chatLogFields)
		}
		tool := choice.tools[index]
		if tool == nil {
			if !c.retain(len("{}")) {
				return
			}
			tool = make(chatLogFields)
			choice.tools[index] = tool
		}
		for key, value := range delta {
			switch key {
			case "index":
			case "function":
				c.mergeObject(tool, key, value, "name", "arguments")
			case "custom":
				c.mergeObject(tool, key, value, "name", "input")
			default:
				c.snapshot(tool, key, value)
			}
		}
	}
}

func (c *chatLogCompletion) mergeObject(fields chatLogFields, key string, raw json.RawMessage, fragments ...string) {
	if isChatLogNull(raw) {
		c.snapshot(fields, key, raw)
		return
	}
	var source map[string]json.RawMessage
	if json.Unmarshal(raw, &source) != nil {
		c.invalid = true
		return
	}
	object, _ := fields[key].(chatLogFields)
	if object == nil {
		object = make(chatLogFields)
		if !c.retainField(fields, key, len("{}")) {
			return
		}
		fields[key] = object
	}
	for name, value := range source {
		if slices.Contains(fragments, name) {
			c.fragment(object, name, value)
		} else {
			c.snapshot(object, name, value)
		}
	}
}

func (c *chatLogCompletion) fragment(fields chatLogFields, key string, raw json.RawMessage) {
	if c.tooLarge || c.invalid {
		return
	}
	if isChatLogNull(raw) {
		c.snapshot(fields, key, raw)
		return
	}
	switch raw[0] {
	case '"':
		var delta string
		if json.Unmarshal(raw, &delta) != nil {
			c.invalid = true
			return
		}
		text, ok := fields[key].(*chatLogText)
		if !ok {
			if !chatLogUnset(fields[key]) {
				c.invalid = true
				return
			}
			if !c.retainField(fields, key, len(`""`)) {
				return
			}
			text = new(chatLogText)
			fields[key] = text
		}
		if c.retain(len(delta)) {
			text.WriteString(delta)
		}
	case '[':
		var delta []json.RawMessage
		if json.Unmarshal(compactChatLogJSON(raw), &delta) != nil {
			c.invalid = true
			return
		}
		items, ok := fields[key].([]json.RawMessage)
		if !ok {
			if !chatLogUnset(fields[key]) {
				c.invalid = true
				return
			}
			if !c.retainField(fields, key, len("[]")) {
				return
			}
			items = []json.RawMessage{}
		}
		for _, item := range delta {
			if !c.retain(len(item)) {
				return
			}
		}
		fields[key] = append(items, delta...)
	default:
		c.snapshot(fields, key, raw)
	}
}

func (c *chatLogCompletion) snapshot(fields chatLogFields, key string, raw json.RawMessage) {
	if c.tooLarge || c.invalid || !chatLogUnset(fields[key]) {
		return
	}
	delta := compactChatLogJSON(raw)
	size := len(delta)
	if isChatLogNull(delta) {
		size = 0 // A later fragment may replace null with a shorter JSON value.
	}
	if c.retainField(fields, key, size) {
		fields[key] = delta
	}
}

func chatLogUnset(value any) bool {
	if raw, ok := value.(json.RawMessage); ok {
		return isChatLogNull(raw)
	}
	return value == nil
}

func isChatLogNull(raw json.RawMessage) bool { return bytes.Equal(raw, []byte("null")) }

func compactChatLogJSON(raw json.RawMessage) json.RawMessage {
	var compact bytes.Buffer
	_ = json.Compact(&compact, raw)
	return compact.Bytes()
}

func (c *chatLogCompletion) retainField(fields chatLogFields, key string, size int) bool {
	if _, exists := fields[key]; !exists {
		size += len(key)
	}
	return c.retain(size)
}

// Count only bytes that must survive in the final object. Its exact encoded
// size, including escaping and delimiters, is checked after the stream ends.
func (c *chatLogCompletion) retain(size int) bool {
	if c.tooLarge || c.invalid {
		return false
	}
	if size > c.limit-c.size {
		c.tooLarge = true
		return false
	}
	c.size += size
	if len(c.usage) > c.limit-c.size {
		c.usage = nil
		c.usageLarge = true
	}
	return true
}

func (c *chatLogCompletion) body() requestlog.Body {
	if c.tooLarge {
		return requestlog.Body{State: requestlog.StateTooLarge}
	}
	if c.invalid || len(c.choices) == 0 {
		return requestlog.Body{State: requestlog.StateNoFinal}
	}
	if c.usageLarge {
		return requestlog.Body{State: requestlog.StateTooLarge}
	}
	choices := make([]chatLogFields, 0, len(c.choices))
	for _, index := range slices.Sorted(maps.Keys(c.choices)) {
		choice := c.choices[index]
		if choice.fields["finish_reason"] == nil {
			choice.fields["finish_reason"] = json.RawMessage("null")
		}
		if chatLogUnset(choice.message["role"]) {
			choice.message["role"] = "assistant"
		}
		if choice.message["content"] == nil {
			choice.message["content"] = json.RawMessage("null")
		}
		if len(choice.tools) > 0 {
			tools := make([]chatLogFields, 0, len(choice.tools))
			for _, index := range slices.Sorted(maps.Keys(choice.tools)) {
				tools = append(tools, choice.tools[index])
			}
			choice.message["tool_calls"] = tools
		}
		choice.fields["message"] = choice.message
		choices = append(choices, choice.fields)
	}
	c.fields["object"] = "chat.completion"
	c.fields["choices"] = choices
	if len(c.usage) > 0 {
		c.fields["usage"] = c.usage
	}
	data, err := json.Marshal(c.fields)
	if err != nil {
		return requestlog.Body{State: requestlog.StateNoFinal}
	}
	if len(data) > c.limit {
		return requestlog.Body{State: requestlog.StateTooLarge}
	}
	return requestlog.Body{State: requestlog.StateSaved, Format: requestlog.JSONFormat, Data: data}
}
