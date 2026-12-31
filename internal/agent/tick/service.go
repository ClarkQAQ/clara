package tick

import (
	"clara/internal/agent/execution"
	"clara/internal/agent/host"
	"clara/internal/agent/prompting"
	"clara/internal/agent/scheduler"
	"clara/internal/agent/toolset"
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
