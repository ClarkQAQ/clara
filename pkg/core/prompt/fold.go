package prompt

import (
	"errors"

	"clara/pkg/model"
)

var (
	ErrFoldEmpty        = errors.New("there is no complete exchange to fold")
	ErrFoldPendingTools = errors.New("unfinished tool calls prevent folding the context")
)

// FoldHistory replaces completed exchanges with a handoff, keeping the active turn intact.
func FoldHistory(history []model.Message, notice string) ([]model.Message, error) {
	cut := ActiveTurn(history)
	if cut <= 0 {
		return nil, ErrFoldEmpty
	}
	pending := map[string]bool{}
	for _, message := range history[:cut] {
		for _, part := range message.Content {
			if call, ok := model.AsMessagePart[model.ToolCallPart](part); ok && !call.ProviderExecuted {
				pending[call.ToolCallID] = true
			}
			if result, ok := model.AsMessagePart[model.ToolResultPart](part); ok {
				delete(pending, result.ToolCallID)
			}
		}
	}
	if len(pending) > 0 {
		return nil, ErrFoldPendingTools
	}
	handoff := model.NewUserMessage(notice)
	handoff.Metadata = &model.MessageMetadata{Kind: "handoff"}
	return append([]model.Message{handoff}, history[cut:]...), nil
}

// FoldedAnchors maps a successful FoldHistory operation's original boundaries
// to the handoff and the retained active turn.
func FoldedAnchors(history []model.Message) []int {
	cut := ActiveTurn(history)
	anchors := make([]int, len(history)+1)
	for i := cut; i < len(anchors); i++ {
		anchors[i] = 1 + i - cut
	}
	return anchors
}
