package knowledge

import "clara/internal/agent/host"

type Service struct {
	*host.Persistence
	*host.Storage
}
