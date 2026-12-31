package suggestions

import (
	"context"
	"sync"

	"clara/internal/selected/chat/cloud/host"
)

type Service struct {
	*host.Persistence
	*host.Signals
	mu                sync.Mutex
	suggestionCancels map[string]context.CancelFunc
}

func New(persistence *host.Persistence, signals *host.Signals) *Service {
	return &Service{
		Persistence:       persistence,
		Signals:           signals,
		suggestionCancels: make(map[string]context.CancelFunc),
	}
}
