package tool

import (
	"context"
	"sync"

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
	rules   map[clarafs.Path]string
}

// NewFiles creates a filesystem tool set.
func NewFiles(reader clarafs.Reader) *Files {
	storage, ok := reader.(clarafs.FS)
	if !ok {
		storage = clarafs.At(reader, "/")
	}
	return &Files{service: clarafs.New(storage), rules: map[clarafs.Path]string{}}
}

// All returns every filesystem tool.
func (s *Files) All() []Tool {
	return []Tool{
		s.List(), s.Stat(), s.Instructions(), s.Read(), s.View(), s.Write(), s.Edit(),
		s.Mkdir(), s.Remove(), s.Move(), s.Copy(), s.Glob(), s.Grep(),
	}
}

func (s *Files) cleanPath(raw string) (clarafs.Path, error) {
	return clarafs.ResolvePath(s.service.FS, raw)
}
