package runtime

import (
	runevents "clara/internal/agent/events"
	"clara/internal/agent/host"
)

type Service struct {
	*host.Persistence `do:""`
	Events            *runevents.Service `do:""`
}
