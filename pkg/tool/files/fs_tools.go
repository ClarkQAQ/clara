// Package files binds file operations and edit tracking to a host filesystem.
package files

import (
	"context"
	"crypto/sha256"
	"sync"

	"clara/pkg/tool"
	clarafs "clara/pkg/tool/fs"
	imagefile "clara/pkg/tool/fs/image"
)

// Files owns one session's filesystem tools and project instructions.
type Files struct {
	// SearchSource is an optional host policy, set before tools are used.
	// It applies only to glob and grep, not direct reads or file mutations.
	SearchSource func(context.Context, clarafs.Path, bool) (clarafs.FS, error)
	// InstructionsSource optionally resolves rules in the host path namespace.
	InstructionsSource func(context.Context, clarafs.Path) (string, error)

	ImageOptions imagefile.Options

	service *clarafs.Service
	mu      sync.Mutex
	rules   map[[sha256.Size]byte]bool
}

// New creates a filesystem tool set.
func New(reader clarafs.Reader) *Files {
	storage, ok := reader.(clarafs.FS)
	if !ok {
		storage = clarafs.At(reader, "/")
	}
	return &Files{service: clarafs.New(storage), rules: make(map[[sha256.Size]byte]bool)}
}

// All returns the read, view, write and edit tools in the built-in catalog.
func (s *Files) All() []tool.Tool {
	return []tool.Tool{s.Read(), s.View(), s.Write(), s.Edit()}
}

func (s *Files) cleanPath(raw string) (clarafs.Path, error) {
	return clarafs.ResolvePath(s.service.FS, raw)
}
