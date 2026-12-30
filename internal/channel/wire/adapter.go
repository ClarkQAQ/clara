package wire

import (
	"context"
	"errors"
	"fmt"
	"time"
)

type AttachmentType string

const (
	AttachmentFile    AttachmentType = "file"
	AttachmentImage   AttachmentType = "image"
	AttachmentSticker AttachmentType = "sticker"
	AttachmentVoice   AttachmentType = "voice"
	AttachmentAudio   AttachmentType = "audio"
	AttachmentVideo   AttachmentType = "video"
)

func AttachmentTypes(platform string) []AttachmentType {
	switch platform {
	case "telegram":
		return []AttachmentType{AttachmentFile, AttachmentImage, AttachmentSticker, AttachmentVoice, AttachmentAudio, AttachmentVideo}
	case "wechat":
		return []AttachmentType{AttachmentFile, AttachmentImage, AttachmentSticker}
	case "web":
		return []AttachmentType{AttachmentFile, AttachmentSticker}
	default:
		return nil
	}
}

type FileSizeError struct{ Limit int64 }

func (e *FileSizeError) Error() string {
	return fmt.Sprintf("Attachment exceeds the upload limit (%d bytes)", e.Limit)
}

type File struct {
	Name  string
	Mime  string
	Body  []byte
	Type  AttachmentType
	Media *FileMedia
}

type FileMedia struct {
	Duration      time.Duration
	Width, Height int
	Silent        bool
	Streamable    bool
}

const (
	ChatPrivate = "private"
	ChatGroup   = "group"
	SenderUser  = "user"
	SenderChat  = "chat"
)

type InboundSource struct {
	Platform   string `json:"platform,omitempty"`
	Chat       string `json:"chat,omitempty"`
	SenderKind string `json:"sender_kind,omitempty"`
	SenderID   string `json:"sender_id,omitempty"`
	SenderName string `json:"sender_name,omitempty"`
	QuotedText string `json:"quoted_text,omitempty"`
}

type InboundMetadata struct {
	NativeMessageID string `json:"native_message_id,omitempty"`
	TopicID         int    `json:"topic_id,omitempty"`
}

type DeliveryMetadata struct {
	QuoteMessageID string `json:"quote_message_id,omitempty"`
	TopicID        int    `json:"topic_id,omitempty"`
	TopicSourceKey string `json:"topic_source_key,omitempty"`
}

type InboundQuote struct {
	Text  string
	Files []File
}

type Inbound struct {
	ID, Peer, Text, ReplyKey string
	Files                    []File
	Source                   InboundSource
	Metadata                 InboundMetadata
	Group                    bool
	Directed                 bool
	PairingText              string // Plain text or the arguments of an explicit pairing command.
	PairingCommand           bool
	Collect                  func(context.Context) ([]File, error)
	Respond                  func(context.Context, string) error

	// ResolveQuote runs after route authorization and may return partial content with an error.
	ResolveQuote func(context.Context) (InboundQuote, error)
}

type Receiver func(Inbound) error

type Adapter interface {
	Sender
	Receive(context.Context, string, Receiver) (string, error)
	Close() error
}

type Sender interface {
	Send(context.Context, SendOptions, string) error
}

type SendOptions struct {
	ReplyKey       string
	ContextToken   string
	QuoteMessageID string
	TopicID        int
}

type SharedAdapter interface {
	Run(context.Context, func(context.Context, Inbound) error)
	ForPeer(string) Sender
	Username() string
}

type FileSender interface {
	SendFile(context.Context, SendOptions, File) error
}

// FilePreparer validates and converts native media before a delivery can send anything.
type FilePreparer interface {
	PrepareFile(context.Context, File) (File, error)
}

type TopicResolver interface {
	ResolveTopic(context.Context, string) (int, error)
}

type TypingOptions struct {
	TopicID      int
	ContextToken string
}

type TypingSession interface {
	SetTyping(context.Context, bool) error
}

type TypingSender interface {
	Typing(context.Context, TypingOptions) (TypingSession, error)
}

const (
	DeliveryQuoteUnavailable      = "quote_unavailable"
	DeliveryAttachmentUnavailable = "attachment_unavailable"
)

var (
	ErrUnavailable           = errors.New("channel not connected")
	ErrQuoteUnavailable      = errors.New("quote target is unavailable")
	ErrAttachmentUnavailable = errors.New("attachment cannot be sent in the requested format")
)
