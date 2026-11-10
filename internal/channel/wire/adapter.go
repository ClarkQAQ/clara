package wire

import (
	"context"
	"errors"
)

type File struct {
	Name string
	Mime string
	Body []byte
}

type Inbound struct {
	ID, Peer, Text, ReplyKey string
	Files                    []File
}

type Receiver func(Inbound) error

type Adapter interface {
	Receive(context.Context, string, Receiver) (string, error)
	Send(context.Context, string, string) error
	Close() error
}

type FileSender interface {
	SendFile(context.Context, string, File) error
}

var ErrUnavailable = errors.New("channel not connected")
