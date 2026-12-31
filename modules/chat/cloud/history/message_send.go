package history

import (
	"bytes"
	"encoding/json"
	"fmt"

	"clara/internal/selected/channels/cloud/wire"
	"clara/internal/selected/chat/cloud/host"
)

type SendOutput struct {
	ReportIDs   []string         `json:"report_ids,omitempty" description:"Immutable delegation report IDs covered by this send. Aggregate related results in one batch."`
	Purpose     string           `json:"purpose,omitempty" enum:"result,attention" description:"Requires report_ids. Result after verification, or attention for an outstanding decision."`
	Channel     string           `json:"channel" minLength:"1"`
	Text        string           `json:"text,omitempty" description:"Required when no attachments are sent."`
	Attachments []SendAttachment `json:"attachments,omitempty"`
	ReplyTo     string           `json:"reply_to,omitempty" description:"Optional message ID such as #42 from the same channel. Set this to quote a specific message in the channel."`
}

type SendAttachment struct {
	Path string              `json:"path" minLength:"1" description:"Local workspace file path."`
	Type wire.AttachmentType `json:"type" enum:"file,image,sticker,voice,audio,video" description:"Delivery format supported by the destination channel."`
}

func (a *SendAttachment) UnmarshalJSON(raw []byte) error {
	if len(raw) > 0 && raw[0] == '"' {
		var name string
		if err := json.Unmarshal(raw, &name); err != nil {
			return err
		}
		*a = SendAttachment{Path: name}
		return nil
	}
	type attachment SendAttachment
	var item attachment
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&item); err != nil {
		return err
	}
	if item.Path == "" || item.Type == "" {
		return fmt.Errorf("%w: each attachment needs path and type", host.ErrInvalid)
	}
	*a = SendAttachment(item)
	return nil
}

type SentMessage struct {
	ID        string `json:"message_id"`
	Status    string `json:"status"`
	Reference string `json:"-"`
}
