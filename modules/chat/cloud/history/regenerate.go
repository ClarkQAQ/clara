package history

import (
	"clara/ent/cloud/message"
	"clara/ent/cloud/predicate"
)

func ConversationalMessage() predicate.Message {
	return message.And(message.SendKeyEQ(""), message.Or(message.RoleIn("user", "clara", "channel"),
		message.And(message.RoleEQ("assistant"), message.AttachmentIsNil())))
}
