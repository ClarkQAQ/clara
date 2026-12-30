package runtime

import (
	runevents "clara/internal/agent/events"
	"clara/internal/agent/host"
)

type Service struct {
	*host.Persistence
	Events *runevents.Service
}
