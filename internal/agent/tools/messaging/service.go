package messaging

import (
	"clara/internal/agent/host"
	ticktools "clara/internal/agent/tools/tick"
)

type Service struct {
	*host.Persistence `do:""`
	*host.Delivery    `do:""`
	*host.Storage     `do:""`
	TickTools         *ticktools.Service `do:""`
}
