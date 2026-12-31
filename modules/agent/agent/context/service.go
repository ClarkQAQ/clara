package context

import chatsearch "clara/internal/selected/chat/cloud/search"

type Service struct {
	Search *chatsearch.Service `do:""`
}
