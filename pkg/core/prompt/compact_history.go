package prompt

import (
	"clara/pkg/core"
	"clara/pkg/model"
)

// compactedHistory keeps durable policy, recent user messages, and their original
// order. The handoff closes the old window before any unsent input is appended.
func compactedHistory(history []model.Message, active, end int, remaining int64, handoff model.Message) ([]model.Message, []int, int64) {
	var historicalUsed int64
	retained := make([]model.Message, end)
	boundary, note := core.HandoffBoundary(history[:end])
	if boundary != 0 {
		retained[boundary-1] = model.NewUserMessage(note)
	}
	for i := end - 1; i >= 0; i-- {
		msg := history[i]
		switch msg.Role {
		case model.MessageRoleDeveloper, model.MessageRoleSystem:
			retained[i] = msg
		case model.MessageRoleUser:
			if i < boundary || handoffMessage(msg) || msg.Metadata != nil && msg.Metadata.Kind == "context" {
				continue
			}
			if i >= active {
				retained[i] = msg
				for _, part := range msg.Content {
					if text, ok := model.AsMessagePart[model.TextPart](part); ok {
						remaining = max(0, remaining-tokensForBytes(len(text.Text)))
					}
				}
				continue
			}
			var text []model.MessagePart
			var cost int64
			for _, part := range msg.Content {
				if value, ok := model.AsMessagePart[model.TextPart](part); ok && value.Text != "" {
					text = append(text, part)
					cost += tokensForBytes(len(value.Text))
				}
			}
			if cost > remaining {
				remaining = 0
			} else if cost > 0 {
				remaining -= cost
				historicalUsed += cost
				msg.Content = text
				retained[i] = msg
			}
		}
	}

	out := make([]model.Message, 0, len(history)+1)
	anchors := make([]int, len(history)+1)
	for i, msg := range retained {
		anchors[i] = len(out)
		if msg.Role != "" {
			out = append(out, msg)
		}
	}
	out = append(out, handoff)
	for i := end; i < len(history); i++ {
		anchors[i] = len(out)
		out = append(out, history[i])
	}
	anchors[len(history)] = len(out)
	return out, anchors, historicalUsed
}
