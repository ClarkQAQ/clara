package project

import (
	"clara/internal/agent/host"
	"clara/internal/agent/projects"
)

type Service struct {
	*host.Persistence
	Projects *projects.Service
}
