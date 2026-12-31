package library

import "clara/internal/agent/host"

type Service struct {
	*host.Storage `do:""`
}
