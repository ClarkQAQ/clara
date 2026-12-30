package subscriptions

import (
	chats "clara/internal/agent/conversation"
	"clara/internal/agent/host"
)

type Service struct {
	*host.Persistence
	*host.Policy
	*host.Channels
	*host.Storage
	*host.Signals
	Conversations *chats.Service
}
