package speech

import "clara/internal/agent/host"

type Service struct {
	*host.Persistence
	*host.Channels
	*host.Storage
}
