package tick

import (
	"clara/internal/selected/chat/cloud/host"
	"clara/internal/selected/chat/cloud/subscriptions"
)

type Service struct {
	*host.Policy  `do:""`
	Subscriptions *subscriptions.Service `do:""`
}
