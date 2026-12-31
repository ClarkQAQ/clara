package terminals

import "clara/internal/agent/host"

type Service struct {
	*host.Persistence `do:""`
	*host.Storage     `do:""`
	terminals         registry
}
