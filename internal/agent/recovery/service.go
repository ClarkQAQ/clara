package recovery

import "clara/internal/agent/host"

type Service struct {
	*host.Persistence
	*host.Policy
}
