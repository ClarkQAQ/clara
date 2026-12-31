package runtime

import (
	runevents "clara/internal/selected/chat/cloud/events"
	"clara/internal/selected/chat/cloud/host"
)

type Service struct {
	*host.Persistence `do:""`
	Events            *runevents.Service `do:""`
}
