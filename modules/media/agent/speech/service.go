package speech

import "clara/internal/selected/chat/cloud/host"

type Service struct {
	*host.Persistence `do:""`
	*host.Channels    `do:""`
	*host.Storage     `do:""`
}
