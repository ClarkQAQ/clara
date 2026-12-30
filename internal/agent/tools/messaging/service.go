package messaging

import (
	"clara/internal/agent/host"
	ticktools "clara/internal/agent/tools/tick"
)

type Service struct {
	*host.Persistence
	*host.Delivery
	*host.Storage
	TickTools *ticktools.Service
}
