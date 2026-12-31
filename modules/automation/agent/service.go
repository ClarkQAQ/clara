package automation

import (
	automations "clara/internal/selected/automation/cloud"
	"clara/internal/selected/chat/cloud/host"
)

type Service struct {
	*host.Persistence `do:""`
	Automation        *automations.Service `do:""`
}
