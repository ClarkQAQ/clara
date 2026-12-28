package model

import (
	"encoding/base64"
	"encoding/json"
	"net/url"
	"strconv"
	"strings"
	"unicode"
)

// ScriptMentionsTool matches whole names in either raw source or JSON arguments.
// In particular, "review" and "preview" do not refer to the "view" tool.
func ScriptMentionsTool(input, name string) bool {
	if name == "" || !strings.Contains(input, name) {
		return false
	}
	for token := range strings.FieldsFuncSeq(input, func(r rune) bool {
		return r != '_' && r != '$' && !unicode.IsLetter(r) && !unicode.IsDigit(r)
	}) {
		if token == name {
			return true
		}
	}
	return false
}

// ProjectScriptResumes keeps local Code Mode continuations out of the model's
// tool calls. They have no provider-issued call ID or reasoning item. Preserve
// the original exchange and deliver the resumed result where it became known.
func ProjectScriptResumes(messages []Message) []Message {
	var out []Message
	start := 0
	for i := 1; i < len(messages); i++ {
		assistant, tool := messages[i-1], messages[i]
		if tool.Role != MessageRoleTool || len(tool.Content) != 1 || assistant.Role != MessageRoleAssistant || len(assistant.Content) != 1 {
			continue
		}
		call, ok := AsMessagePart[ToolCallPart](assistant.Content[0])
		if !ok || call.ProviderExecuted || call.ToolName != "codemode" {
			continue
		}
		result, ok := AsMessagePart[ToolResultPart](tool.Content[0])
		if !ok || result.ProviderExecuted || result.ToolCallID != call.ToolCallID || !strings.Contains(result.ClientMetadata, `"script_resumed"`) {
			continue
		}
		var meta struct {
			Resumed bool `json:"script_resumed"`
		}
		if json.Unmarshal([]byte(result.ClientMetadata), &meta) != nil || !meta.Resumed {
			continue
		}
		message, ok := scriptResumeContext(call, result)
		if !ok {
			continue
		}
		out = append(out, messages[start:i-1]...)
		out = append(out, message)
		start = i + 1
	}
	if out == nil {
		return messages
	}
	return append(out, messages[start:]...)
}

func scriptResumeContext(call ToolCallPart, result ToolResultPart) (Message, bool) {
	var segments []string
	var parts []ToolImage
	end := 0
	if text, ok := AsToolResultOutputType[ToolResultOutputContentText](result.Output); ok {
		segments = []string{text.Text}
	} else if failure, ok := AsToolResultOutputType[ToolResultOutputContentError](result.Output); ok && failure.Error != nil {
		segments = []string{"Error: " + failure.Error.Error()}
	} else if media, ok := AsToolResultOutputType[ToolResultOutputContentMedia](result.Output); ok {
		parts = media.Parts()
		segments = media.TextSegments()
		if segments[0] != media.Text {
			end = len(parts)
		}
	} else {
		return Message{}, false
	}
	segments[end] += "\n</codemode_resume>"
	message := NewUserMessage("<codemode_resume>\n" + call.Input + "\nOutput:\n" + segments[0])
	message.Metadata = &MessageMetadata{Kind: "context"}
	for i, part := range parts {
		data, err := base64.StdEncoding.DecodeString(part.Data)
		if err != nil {
			return Message{}, false
		}
		message.Content = append(message.Content, FilePart{Data: data, MediaType: part.MediaType})
		if text := segments[i+1]; text != "" {
			message.Content = append(message.Content, TextPart{Text: text})
		}
	}
	return message, true
}

// SupportsCodeModeSource identifies Responses models that accept raw JavaScript.
// Deployment aliases without a recognisable model family keep the JSON schema.
func SupportsCodeModeSource(model, endpoint string) bool {
	if parsed, err := url.Parse(endpoint); err == nil && strings.EqualFold(parsed.Hostname(), "openrouter.ai") {
		return false
	}
	name := strings.ToLower(model)
	name = strings.TrimPrefix(name, "openai/")
	version, ok := strings.CutPrefix(name, "gpt-")
	if !ok {
		return false
	}
	end := 0
	for end < len(version) && version[end] >= '0' && version[end] <= '9' {
		end++
	}
	n, err := strconv.Atoi(version[:end])
	return err == nil && n >= 5
}
