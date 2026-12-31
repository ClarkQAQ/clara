package media

import (
	"clara/internal/selected/chat/cloud/host"
	imagetools "clara/internal/selected/media/agent/image"
	speechtools "clara/internal/selected/media/agent/speech"
)

type Service struct {
	*host.Channels `do:""`
	*host.Storage  `do:""`
	ImageTools     *imagetools.Service  `do:""`
	Speech         *speechtools.Service `do:""`
}
