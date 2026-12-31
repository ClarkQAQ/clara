package history

import (
	"context"
	"strings"
	"time"

	ent "clara/ent/cloud"
	"clara/ent/cloud/residentevent"
	"clara/ent/cloud/turninput"
	"clara/internal/selected/channels/cloud/wire"
	turnstate "clara/internal/selected/chat/cloud/turn"
	"clara/internal/selected/storage/cloud"
	"clara/internal/selected/storage/cloud/agentfs"
	questiontool "clara/pkg/tool/question"
)

func WithAttachments(body string, files []MessageAttachment, root string) string {
	var direct, quoted strings.Builder
	direct.WriteString(body)
	for _, file := range files {
		label := "Attachment: "
		if file.Directory {
			label = "Folder attachment: "
		}
		line := "\n" + label + InputAttachmentURI(file)
		if file.Quoted {
			quoted.WriteString(line)
		} else {
			direct.WriteString(line)
		}
	}
	if quoted.Len() > 0 {
		direct.WriteString("\nAttachments from the quoted message:")
		direct.WriteString(quoted.String())
	}
	return direct.String()
}

func InputAttachmentURI(file MessageAttachment) string {
	name := file.Path
	if !blob.IsConversationFilePath(name) {
		name = agentfs.MountRoot + name
	}
	return (agentfs.Target{Scheme: "local", Path: name}).String()
}

type MessageHeader struct {
	ID, InboxMessageID           string
	Event, Channel, ChannelLabel string
	CreatedAt                    int64
	Source                       *wire.InboundSource
	zone                         *time.Location
}

func (header MessageHeader) ForConversation() MessageHeader {
	switch header.Event {
	case "user":
		header.Channel = "web"
	case "clara":
		header.Channel = "internal"
	case "channel":
	default:
		header.Channel = ""
	}
	return header
}

type PendingRunInput struct {
	QuestionReplies                                               questiontool.Replies
	ID, Role, Body, ReplyTo, QuotedBody, ChannelID, QuestionQuote string
	MessageKey, ChannelLabel, QuoteRef                            string
	ChannelSource                                                 *wire.InboundSource
	Attachments                                                   []MessageAttachment
	CreatedAt, MessageID, ResidentEventID                         int64
	RevisedRequest, ChannelQuote                                  bool
}

func HasDeliveredInput(ctx context.Context, tx *ent.Tx, j turnstate.Job) (bool, error) {
	delivered, err := tx.TurnInput.Query().Where(turninput.TurnIDEQ(j.Turn), turninput.DeliveredEQ(true)).Exist(ctx)
	if err != nil || delivered || j.Kind != "clara" {
		return delivered, err
	}
	return tx.ResidentEvent.Query().Where(residentevent.RunIDEQ(j.Turn), residentevent.DeliveredEQ(true)).Exist(ctx)
}
