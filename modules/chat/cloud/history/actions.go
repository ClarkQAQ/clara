package history

import (
	"context"

	ent "clara/ent/cloud"
	"clara/ent/cloud/message"
	"clara/internal/selected/channels/cloud/wire"
)

type MessageAttachment struct {
	LinkID     string              `json:"-"`
	Path       string              `json:"path"`
	Name       string              `json:"name"`
	SourcePath string              `json:"source_path,omitempty"`
	MIME       string              `json:"mime,omitempty"`
	Directory  bool                `json:"directory,omitempty"`
	Quoted     bool                `json:"quoted,omitempty"`
	SendType   wire.AttachmentType `json:"send_type,omitempty"`
}

func ReplyMessage(ctx context.Context, client *ent.Client, conversation, key string) (*ent.Message, error) {
	return client.Message.Query().Where(message.ConversationIDEQ(conversation), message.KeyEQ(key)).Only(ctx)
}
