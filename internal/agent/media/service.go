package media

import (
	"clara/internal/agent/host"
	imagetools "clara/internal/agent/tools/image"
	speechtools "clara/internal/agent/tools/speech"
)

type Service struct {
	*host.Channels
	*host.Storage
	ImageTools *imagetools.Service
	Speech     *speechtools.Service
}
