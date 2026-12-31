package recovery

import "clara/internal/selected/chat/cloud/host"

type Service struct {
	*host.Persistence `do:""`
	*host.Policy      `do:""`
}
