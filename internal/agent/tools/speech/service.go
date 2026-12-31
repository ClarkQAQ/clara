package speech

import "clara/internal/agent/host"

type Service struct {
	*host.Persistence `do:""`
	*host.Channels    `do:""`
	*host.Storage     `do:""`
}
