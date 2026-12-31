package library

import "clara/internal/selected/chat/cloud/host"

type Service struct {
	*host.Storage `do:""`
}
