package titles

import (
	"context"
	"sync"

	"clara/internal/agent/host"
)

type Service struct {
	*host.Persistence
	*host.Policy
	*host.Models
	*host.Signals
	mu                sync.Mutex
	titleConversation string
	titleCancel       context.CancelFunc
}
