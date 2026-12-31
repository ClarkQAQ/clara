package subscriptions

import (
	chats "clara/internal/agent/conversation"
	"clara/internal/agent/host"
)

type Service struct {
	*host.Persistence `do:""`
	*host.Policy      `do:""`
	*host.Channels    `do:""`
	*host.Storage     `do:""`
	*host.Signals     `do:""`
	Conversations     *chats.Service `do:""`
}
