package model

import "slices"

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
