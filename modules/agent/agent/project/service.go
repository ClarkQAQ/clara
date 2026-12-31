package project

import (
	"clara/internal/selected/chat/cloud/host"
	"clara/internal/selected/chat/cloud/projects"
)

type Service struct {
	*host.Persistence `do:""`
	Projects          *projects.Service `do:""`
}
