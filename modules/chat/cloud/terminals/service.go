package terminals

import "clara/internal/selected/chat/cloud/host"

type Service struct {
	*host.Persistence `do:""`
	*host.Storage     `do:""`
	terminals         registry
}
