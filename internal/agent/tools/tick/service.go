package tick

import (
	"clara/internal/agent/host"
	"clara/internal/agent/subscriptions"
)

type Service struct {
	*host.Policy
	Subscriptions *subscriptions.Service
}
