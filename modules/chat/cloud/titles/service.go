package titles

import (
	"context"
	"sync"

	"clara/internal/selected/chat/cloud/host"
)

type Service struct {
	*host.Persistence `do:""`
	*host.Models      `do:""`
	*host.Signals     `do:""`
	mu                sync.Mutex
	titleConversation string
	titleCancel       context.CancelFunc
}
