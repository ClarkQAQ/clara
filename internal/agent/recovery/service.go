package recovery

import "clara/internal/agent/host"

type Service struct {
	*host.Persistence `do:""`
	*host.Policy      `do:""`
}
