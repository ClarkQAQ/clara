package session

import (
	chats "clara/internal/agent/conversation"
	"clara/internal/agent/host"
)

type Service struct {
	*host.Persistence
	*host.Storage
	Conversations *chats.Service
}
