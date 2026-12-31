package session

import (
	chats "clara/internal/agent/conversation"
	"clara/internal/agent/host"
)

type Service struct {
	*host.Persistence `do:""`
	*host.Storage     `do:""`
	Conversations     *chats.Service `do:""`
}
