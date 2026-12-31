package checkpoint

import (
	"clara/internal/selected/storage/cloud/agentfs"
	"clara/pkg/core/prompt"
	"clara/pkg/model"
)

const (
	MemoryFragmentKind = "account_memory_file"
	MemoryLifecycle    = "input:sha256:"
)

// memoryChange is checkpointed with the input batch before its prompt is assembled.
type MemoryChange struct {
	At     int
	Digest string
	Text   string
}

func (m MemoryChange) Fragment() prompt.Fragment {
	return prompt.Fragment{
		Kind: MemoryFragmentKind, Source: "local://" + agentfs.MemoryPath,
		Scope: "account", Lifecycle: MemoryLifecycle + m.Digest, Role: model.MessageRoleUser, Text: m.Text,
	}
}
