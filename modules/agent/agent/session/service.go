package session

import (
	chats "clara/internal/selected/chat/cloud"
	"clara/internal/selected/chat/cloud/host"
)

type Service struct {
	*host.Persistence `do:""`
	*host.Storage     `do:""`
	Conversations     *chats.Service `do:""`
}
