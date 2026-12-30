package redaction

import (
	"encoding/json"
	"slices"
	"strings"

	"clara/pkg/core"
	"clara/pkg/model"
)

const (
	ImageViewToolName     = "view"
	ImageViewResultPrefix = "image-view-result:"

	ImageViewURI     = "image://"
	ImageViewExpired = "The image lifetime has ended."
	ImageOverBudget  = "The image exceeds the remaining model request budget."
)

func RedactImageReasoning(messages []model.Message, from int) []model.Message {
	isReasoning := func(part model.MessagePart) bool { return part != nil && part.GetType() == model.ContentTypeReasoning }
	var out []model.Message
	for i := from; i < len(messages); i++ {
		message := messages[i]
		if slices.ContainsFunc(message.Content, isReasoning) {
			if out == nil {
				out = append(make([]model.Message, 0, len(messages)), messages[:i]...)
			}
			message.Content = slices.DeleteFunc(slices.Clone(message.Content), isReasoning)
			if len(message.Content) == 0 {
				continue
			}
		}
		if out != nil {
			out = append(out, message)
		}
	}
	if out == nil {
		return messages
	}
	return out
}

func PrivateImageCall(name, input string) bool {
	for _, media := range []string{ImageViewToolName} {
		if name == media || name == "codemode" && model.ScriptMentionsTool(input, media) {
			return true
		}
	}
	return false
}

func RedactImageCalls(messages []model.Message) []model.Message {
	var out []model.Message
	for i, message := range messages {
		var parts []model.MessagePart
		for n, part := range message.Content {
			if result, ok := model.AsMessagePart[model.ToolResultPart](part); ok && strings.Contains(result.ClientMetadata, `"script_calls"`) {
				meta := core.ScriptDetails(result.ClientMetadata)
				changed := false
				for j, c := range meta.Calls {
					if PrivateImageCall(c.Name, "") && len(c.Args) != 0 {
						meta.Calls[j].Args = nil
						changed = true
					}
				}
				if changed {
					if parts == nil {
						parts = slices.Clone(message.Content)
					}
					redacted, _ := json.Marshal(meta)
					result.ClientMetadata = string(redacted)
					parts[n] = result
				}
				continue
			}
			call, ok := model.AsMessagePart[model.ToolCallPart](part)
			if !ok || call.Input == "{}" || !PrivateImageCall(call.ToolName, call.Input) {
				continue
			}
			if parts == nil {
				parts = slices.Clone(message.Content)
			}
			call.Input = "{}"
			if call.ToolName == "codemode" {
				call.Input = `{"code":"// Media tool arguments omitted."}`
			}
			parts[n] = call
		}
		if parts != nil {
			if out == nil {
				out = slices.Clone(messages)
			}
			out[i].Content = parts
		}
	}
	if out == nil {
		return messages
	}
	return out
}
