package checkpoint

import "clara/internal/selected/chat/cloud/host"

type Service struct {
	*host.Persistence `do:""`
}
