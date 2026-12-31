package automation

import (
	automations "clara/internal/agent/automation"
	"clara/internal/agent/host"
)

type Service struct {
	*host.Persistence `do:""`
	Automation        *automations.Service `do:""`
}
