package project

import (
	"clara/internal/agent/host"
	"clara/internal/agent/projects"
)

type Service struct {
	*host.Persistence `do:""`
	Projects          *projects.Service `do:""`
}
