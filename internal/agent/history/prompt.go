package history

import (
	"slices"

	"clara/pkg/model"
)

func RemoveLegacyPrompt(messages []model.Message) []model.Message {
	return slices.DeleteFunc(messages, LegacyPromptMessage)
}

func LegacyPromptMessage(message model.Message) bool {
	return message.Role == model.MessageRoleSystem || message.Role == model.MessageRoleDeveloper ||
		message.Metadata != nil && message.Metadata.Kind == "context"
}
