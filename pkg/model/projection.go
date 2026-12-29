package model

import (
	"slices"
	"strings"
)

// RequiresReasoningReplay identifies Responses models that require inline
// reasoning even when a previous endpoint returned an encrypted reference.
func RequiresReasoningReplay(name string) bool {
	name = strings.ToLower(name[strings.LastIndexByte(name, '/')+1:])
	return name == "deepseek" || strings.HasPrefix(name, "deepseek-")
}

// ProjectResponses keeps the original text alongside any opaque reference
// when a tool continuation must also work on a different upstream.
func ProjectResponses(messages []Message, replayReasoning bool) []Message {
	if replayReasoning {
		return slices.Clone(messages)
	}
	return ProjectReasoning(messages, false)
}

// ProjectReasoning mirrors the default protocol encoders. Responses can
// replay encrypted items by ID, while Completions sends reasoning_content.
func ProjectReasoning(messages []Message, completions bool) []Message {
	out := slices.Clone(messages)
	for i, msg := range messages {
		if msg.Role != MessageRoleAssistant {
			continue
		}
		var parts []MessagePart
		for j, part := range msg.Content {
			if reasoning, ok := AsMessagePart[ReasoningPart](part); ok {
				if parts == nil {
					parts = append(make([]MessagePart, 0, len(msg.Content)), msg.Content[:j]...)
				}
				if completions {
					if reasoning.Text == "" {
						continue
					}
					reasoning.ItemID, reasoning.Encrypted = "", nil
				} else {
					if reasoning.ItemID == "" || reasoning.Encrypted == nil {
						continue
					}
					reasoning.Text = ""
				}
				part = reasoning
			}
			if parts != nil {
				parts = append(parts, part)
			}
		}
		if parts != nil {
			out[i].Content = parts
		}
	}
	return out
}
