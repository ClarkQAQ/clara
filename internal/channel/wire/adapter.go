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
	Group                    bool
	Directed                 bool
	PairingText              string // Plain text or the arguments of an explicit pairing command.
	PairingCommand           bool
	Collect                  func(context.Context) ([]File, error)
	Respond                  func(context.Context, string) error
}

type Receiver func(Inbound) error

type Adapter interface {
	Receive(context.Context, string, Receiver) (string, error)
	Send(context.Context, string, string) error
	Close() error
}

type SharedAdapter interface {
	Receive(context.Context, string, Receiver) (string, error)
	ForPeer(string) Adapter
	Close() error
}

type FileSender interface {
	SendFile(context.Context, string, File) error
}

var ErrUnavailable = errors.New("channel not connected")
