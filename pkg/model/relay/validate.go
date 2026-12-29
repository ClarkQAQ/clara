package relay

import (
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"
)

// ValidateConversion checks a request before any upstream or billing operation.
// Same-protocol requests are interpreted by their provider, including extensions.
func ValidateConversion(path string, body []byte, upstream Protocol) error {
	switch path {
	case "/v1/responses/compact":
		if upstream != ProtocolResponses {
			return incompatible("responses/compact")
		}
		return nil
	case "/v1/responses":
		if upstream == ProtocolResponses {
			return nil
		}
	case "/v1/chat/completions":
		if upstream == ProtocolCompletions {
			return nil
		}
	default:
		return incompatible(path)
	}
	var input fields
	if err := json.Unmarshal(body, &input); err != nil {
		return err
	}
	return validateFields(input, upstream)
}

func incompatible(path string) error {
	return fmt.Errorf("cannot convert %s without losing information", path)
}

func onlyFields(data fields, prefix, names string) error {
	allowed := strings.Fields(names)
	for _, key := range slices.Sorted(maps.Keys(data)) {
		if !slices.Contains(allowed, key) {
			return incompatible(prefix + key)
		}
	}
	return nil
}

const commonOptions = "metadata service_tier safety_identifier user frequency_penalty presence_penalty prompt_cache_retention"
const commonRequest = "model temperature top_p stream stream_options store tools tool_choice parallel_tool_calls prompt_cache_key " + commonOptions

func validateFields(input fields, target Protocol) error {
	chat := target == ProtocolResponses
	name := "input"
	allowed := commonRequest + " input instructions reasoning previous_response_id include max_output_tokens text truncation background"
	if chat {
		allowed = commonRequest + " messages n reasoning_effort max_tokens max_completion_tokens response_format verbosity"
		name = "messages"
	}
	if err := onlyFields(input, "", allowed); err != nil {
		return err
	}
	if raw := input["n"]; raw != nil && string(raw) != "1" && string(raw) != "null" {
		return incompatible("n")
	}
	if input["max_tokens"] != nil && input["max_completion_tokens"] != nil {
		return incompatible("max_tokens with max_completion_tokens")
	}
	if raw := input["include"]; raw != nil {
		var include []string
		if json.Unmarshal(raw, &include) != nil || len(include) != 0 {
			return incompatible("include")
		}
	}
	if raw := input["background"]; raw != nil && string(raw) != "false" && string(raw) != "null" {
		return incompatible("background")
	}
	if raw := input["truncation"]; raw != nil && string(raw) != "null" && stringField(raw) != "disabled" {
		return incompatible("truncation")
	}
	for _, option := range []struct{ key, allowed string }{
		{"reasoning", "effort"}, {"text", "format verbosity"}, {"stream_options", "include_usage include_obfuscation"},
	} {
		if raw := input[option.key]; raw != nil {
			var obj fields
			if err := json.Unmarshal(raw, &obj); err != nil {
				return incompatible(option.key)
			}
			if option.key == "stream_options" {
				if value := obj["include_obfuscation"]; value != nil && string(value) != "false" {
					return incompatible("stream_options.include_obfuscation")
				}
				if !chat && obj["include_usage"] != nil {
					return incompatible("stream_options.include_usage")
				}
			}
			if err := onlyFields(obj, option.key+".", option.allowed); err != nil {
				return err
			}
		}
	}
	if err := validateTools(input, chat); err != nil {
		return err
	}
	raw := input[name]
	if !chat && (len(raw) == 0 || raw[0] == '"') {
		return nil
	}
	var items []fields
	if json.Unmarshal(raw, &items) != nil {
		return incompatible(name)
	}
	for i, item := range items {
		prefix := fmt.Sprintf("%s[%d].", name, i)
		if err := validateItem(item, prefix, chat); err != nil {
			return err
		}
	}
	return nil
}

func validateTools(input fields, chat bool) error {
	var tools []fields
	if raw := input["tools"]; raw != nil && json.Unmarshal(raw, &tools) != nil {
		return incompatible("tools")
	}
	for i, tool := range tools {
		prefix := fmt.Sprintf("tools[%d].", i)
		kind := stringField(tool["type"])
		if !chat && kind == "custom" && stringField(tool["name"]) == "codemode" {
			if err := onlyFields(tool, prefix, "type name description format"); err != nil {
				return err
			}
			continue
		}
		if kind != "function" {
			return incompatible(prefix + "type (" + kind + ")")
		}
		if chat {
			if err := onlyFields(tool, prefix, "type function"); err != nil {
				return err
			}
			var nested fields
			if json.Unmarshal(tool["function"], &nested) != nil {
				return incompatible(prefix + "function")
			}
			tool, prefix = nested, prefix+"function."
		}
		if err := onlyFields(tool, prefix, "type name description parameters strict"); err != nil {
			return err
		}
	}
	if raw := input["tool_choice"]; raw != nil && string(raw) != "null" {
		switch stringField(raw) {
		case "auto", "none", "required":
			return nil
		}
		var choice fields
		if json.Unmarshal(raw, &choice) != nil {
			return incompatible("tool_choice")
		}
		kind := stringField(choice["type"])
		if !chat && kind == "custom" && stringField(choice["name"]) == "codemode" {
			return nil
		}
		if kind != "function" {
			return incompatible("tool_choice.type")
		}
		if chat {
			var fn fields
			if json.Unmarshal(choice["function"], &fn) != nil || stringField(fn["name"]) == "" {
				return incompatible("tool_choice.function.name")
			}
			if err := onlyFields(fn, "tool_choice.function.", "name"); err != nil {
				return err
			}
			return onlyFields(choice, "tool_choice.", "type function")
		}
		if stringField(choice["name"]) == "" {
			return incompatible("tool_choice.name")
		}
		return onlyFields(choice, "tool_choice.", "type name")
	}
	return nil
}

func validateItem(item fields, prefix string, chat bool) error {
	kind := stringField(item["type"])
	key := "content"
	role := stringField(item["role"])
	switch {
	case chat:
		if err := onlyFields(item, prefix, "role content refusal tool_calls tool_call_id reasoning_content"); err != nil {
			return err
		}
		var calls []fields
		if raw := item["tool_calls"]; raw != nil && json.Unmarshal(raw, &calls) != nil {
			return incompatible(prefix + "tool_calls")
		}
		for j, call := range calls {
			base := fmt.Sprintf("%stool_calls[%d].", prefix, j)
			if err := onlyFields(call, base, "id type function"); err != nil {
				return err
			}
			if stringField(call["type"]) != "function" {
				return incompatible(base + "type")
			}
			var fn fields
			if json.Unmarshal(call["function"], &fn) != nil {
				return incompatible(base + "function")
			}
			if err := onlyFields(fn, base+"function.", "name arguments"); err != nil {
				return err
			}
		}
	case kind == "function_call":
		return onlyFields(item, prefix, "type id name call_id arguments status")
	case kind == "reasoning":
		if err := onlyFields(item, prefix, "type id status encrypted_content summary content"); err != nil {
			return err
		}
		// An opaque reference or a summary cannot supply Chat's reasoning_content.
		content, err := reasoningText(item["content"], prefix+"content", "reasoning_text")
		if err != nil {
			return err
		}
		if content == "" {
			return incompatible(prefix + "content")
		}
		if raw := item["summary"]; raw != nil {
			summary, err := reasoningText(raw, prefix+"summary", "summary_text")
			if err != nil {
				return err
			}
			if summary != "" && summary != content {
				return incompatible(prefix + "summary")
			}
		}
		return nil
	case kind == "custom_tool_call" && stringField(item["name"]) == "codemode":
		return onlyFields(item, prefix, "type id name call_id input status")
	case kind == "function_call_output" || kind == "custom_tool_call_output":
		if err := onlyFields(item, prefix, "type id call_id output status"); err != nil {
			return err
		}
		key, role = "output", "tool"
	case kind == "message" || kind == "":
		if err := onlyFields(item, prefix, "type id role content status phase"); err != nil {
			return err
		}
		if phase := stringField(item["phase"]); phase != "" && phase != "final_answer" {
			return incompatible(prefix + "phase")
		}
	default:
		return incompatible(prefix + "type (" + kind + ")")
	}
	switch role {
	case "system", "developer", "user", "assistant", "tool":
	default:
		return incompatible(prefix + "role")
	}
	raw := item[key]
	if len(raw) == 0 || raw[0] == '"' {
		return nil
	}
	var parts []fields
	if json.Unmarshal(raw, &parts) != nil {
		return incompatible(prefix + key)
	}
	for i, part := range parts {
		base := fmt.Sprintf("%s%s[%d].", prefix, key, i)
		kind := stringField(part["type"])
		var allowed string
		switch {
		case chat && kind == "text", !chat && (kind == "input_text" || kind == "output_text"):
			allowed = "type text"
			for _, field := range []string{"annotations", "logprobs"} {
				if raw := part[field]; raw != nil && (string(raw) == "[]" || string(raw) == "null") {
					delete(part, field)
				}
			}
		case kind == "refusal" && role == "assistant":
			allowed = "type refusal"
		case chat && kind == "image_url" && (role == "user" || role == "tool"):
			allowed = "type image_url"
			var image fields
			if json.Unmarshal(part["image_url"], &image) != nil || stringField(image["url"]) == "" {
				return incompatible(base + "image_url")
			}
			if err := onlyFields(image, base+"image_url.", "url detail"); err != nil {
				return err
			}
		case !chat && kind == "input_image" && (role == "user" || role == "tool"):
			allowed = "type image_url detail"
		default:
			return incompatible(base + "type (" + kind + ")")
		}
		if err := onlyFields(part, base, allowed); err != nil {
			return err
		}
	}
	return nil
}

func reasoningText(raw json.RawMessage, path, kind string) (string, error) {
	var parts []fields
	if json.Unmarshal(raw, &parts) != nil {
		return "", incompatible(path)
	}
	var text strings.Builder
	for i, part := range parts {
		base := fmt.Sprintf("%s[%d].", path, i)
		if err := onlyFields(part, base, "type text"); err != nil {
			return "", err
		}
		if stringField(part["type"]) != kind {
			return "", incompatible(base + "type")
		}
		var value *string
		if json.Unmarshal(part["text"], &value) != nil || value == nil {
			return "", incompatible(base + "text")
		}
		text.WriteString(*value)
	}
	return text.String(), nil
}
