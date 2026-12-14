package agent

import (
	"context"
	"sync"
	"sync/atomic"

	"clara/internal/agentfs"
	"clara/internal/db/entstore"
	"clara/internal/toolchannel"
	"clara/pkg/tool"
)

func (j job) appendRecognitionTools(tools []tool.Tool, files agentfs.Files) []tool.Tool {
	if j.documents != nil {
		tools = append(tools, j.documents.tool(files))
	}
	if j.asr != nil {
		tools = append(tools, j.asr.tool(files))
	}
	return tools
}

type recognitionKey struct {
	channel, path, revision, purpose string
}

type recognitionRead[T any] struct {
	done   chan struct{}
	result T
	err    error
}

// A run shares successful recognitions and in-flight uploads with its children.
// Every reader rechecks its own workspace and the current account entitlement.
type recognitionSession[T any] struct {
	channels      *toolchannel.Service
	account, kind string
	maxBytes      int64
	privateUsed   atomic.Bool
	mu            sync.Mutex
	reads         map[recognitionKey]*recognitionRead[T]
}

func newRecognitionSession[T any](channels *toolchannel.Service, account, kind string, maxBytes int64) recognitionSession[T] {
	return recognitionSession[T]{channels: channels, account: account, kind: kind, maxBytes: maxBytes, reads: make(map[recognitionKey]*recognitionRead[T])}
}

func (s *recognitionSession[T]) readFile(ctx context.Context, files agentfs.Files, path, purpose string,
	recognize func(context.Context, toolchannel.Channel, agentfs.FileSource, string) (T, error)) (T, error) {
	var zero T
	ctx = entstore.WithoutDebugLogging(ctx)
	source, err := files.ReadFileSource(ctx, path, s.maxBytes)
	if err != nil {
		return zero, err
	}
	if source.Sensitive {
		s.privateUsed.Store(true)
	}
	channel, err := s.channels.Resolve(ctx, s.account, s.kind)
	if err != nil {
		return zero, err
	}
	key := recognitionKey{channel.ID, source.Canonical, source.Revision, purpose}
	s.mu.Lock()
	read := s.reads[key]
	if read == nil {
		read = &recognitionRead[T]{done: make(chan struct{})}
		s.reads[key] = read
		go func(file agentfs.FileSource) {
			defer close(read.done)
			read.result, read.err = recognize(ctx, channel, file, purpose)
			if read.err != nil {
				s.mu.Lock()
				delete(s.reads, key)
				s.mu.Unlock()
			}
		}(source)
	}
	s.mu.Unlock()
	source.Data = nil
	select {
	case <-ctx.Done():
		return zero, ctx.Err()
	case <-read.done:
	}
	if read.err != nil {
		return zero, read.err
	}
	if err := files.ValidateFileSource(ctx, source, s.maxBytes); err != nil {
		return zero, err
	}
	return read.result, nil
}
