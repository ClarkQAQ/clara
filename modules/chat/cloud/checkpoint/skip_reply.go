package checkpoint

import (
	"encoding/json"
	"slices"

	chatlog "clara/internal/selected/chat/cloud/history"
	"clara/pkg/model"
)

var AcceptedReplyStates = []string{"delivered", "confirmed", "pending", "sending", "interrupted"}

func acceptedReplyStatus(status string) bool {
	return slices.Contains(AcceptedReplyStates, status)
}

func (state *State) RecordAcceptedReply(result model.ToolResultPart) {
	if state.StagedReplyInputID == 0 || result.ProviderExecuted {
		return
	}
	output, ok := model.AsToolResultOutputType[model.ToolResultOutputContentText](result.Output)
	if !ok {
		return
	}
	var receipt chatlog.SentMessage
	if json.Unmarshal([]byte(output.Text), &receipt) == nil && acceptedReplyStatus(receipt.Status) {
		state.ReplyAcceptedFor = new(state.StagedReplyInputID)
	}
}
