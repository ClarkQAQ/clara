package subscriptions

import (
	chats "clara/internal/selected/chat/cloud"
	"clara/internal/selected/chat/cloud/host"
)

type Service struct {
	*host.Persistence `do:""`
	*host.Policy      `do:""`
	*host.Channels    `do:""`
	*host.Storage     `do:""`
	*host.Signals     `do:""`
	Conversations     *chats.Service `do:""`
}
