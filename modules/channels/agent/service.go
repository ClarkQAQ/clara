package messaging

import (
	"clara/internal/selected/chat/cloud/host"
	ticktools "clara/internal/selected/personal-agent/agent"
)

type Service struct {
	*host.Persistence `do:""`
	*host.Delivery    `do:""`
	*host.Storage     `do:""`
	TickTools         *ticktools.Service `do:""`
}
