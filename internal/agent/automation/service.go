package automation

import (
	chats "clara/internal/agent/conversation"
	"clara/internal/agent/host"
)

type Service struct {
	*host.Persistence
	*host.AutomationKeys
	*host.Storage
	*host.Signals
	Conversations *chats.Service
}
