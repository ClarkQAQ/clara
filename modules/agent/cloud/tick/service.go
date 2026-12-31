package tick

import (
	"clara/internal/selected/agent/cloud/execution"
	"clara/internal/selected/agent/cloud/toolset"
	"clara/internal/selected/chat/cloud/host"
	"clara/internal/selected/chat/cloud/prompting"
	"clara/internal/selected/chat/cloud/scheduler"
)

type Service struct {
	*host.Persistence `do:""`
	*host.Policy      `do:""`
	*host.Models      `do:""`
	*host.Storage     `do:""`
	*host.Signals     `do:""`
	Execution         *execution.Service `do:""`
	Prompting         *prompting.Service `do:""`
	Scheduler         *scheduler.Service `do:""`
	Tools             *toolset.Service   `do:""`
}
