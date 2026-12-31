package context

import chatsearch "clara/internal/agent/search"

type Service struct {
	Search *chatsearch.Service `do:""`
}
