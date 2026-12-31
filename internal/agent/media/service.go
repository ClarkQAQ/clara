package media

import (
	"clara/internal/agent/host"
	imagetools "clara/internal/agent/tools/image"
	speechtools "clara/internal/agent/tools/speech"
)

type Service struct {
	*host.Channels `do:""`
	*host.Storage  `do:""`
	ImageTools     *imagetools.Service  `do:""`
	Speech         *speechtools.Service `do:""`
}
