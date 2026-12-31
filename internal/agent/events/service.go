package events

import "clara/internal/agent/host"

type Service struct {
	*host.Persistence `do:""`
}
