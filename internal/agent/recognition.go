package agent

import (
	"context"
	"sync"
	"sync/atomic"

	"clara/internal/agentfs"
	"clara/internal/runtimesettings"
	store "clara/internal/store/cloud"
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
	channels    *toolchannel.Service
	account     string
	advertised  runtimesettings.ToolLimits
	privateUsed atomic.Bool
	mu          sync.Mutex
	reads       map[recognitionKey]*recognitionRead[T]
}

func newRecognitionSession[T any](channels *toolchannel.Service, account string, limits runtimesettings.ToolLimits) recognitionSession[T] {
	return recognitionSession[T]{channels: channels, account: account, advertised: limits.Effective(), reads: make(map[recognitionKey]*recognitionRead[T])}
}

func (s *recognitionSession[T]) readFile(ctx context.Context, files agentfs.Files, channelID, path, purpose string,
	recognize func(context.Context, agentfs.FileSource) (T, error)) (T, error) {
	var zero T
	ctx = store.WithoutDebugLogging(ctx)
	source, err := files.ReadFileSource(ctx, path, 0)
	if err != nil {
		return zero, err
	}
	if source.Sensitive {
		s.privateUsed.Store(true)
	}
	key := recognitionKey{channelID, source.Canonical, source.Revision, purpose}
	s.mu.Lock()
	read := s.reads[key]
	if read == nil {
		read = &recognitionRead[T]{done: make(chan struct{})}
		s.reads[key] = read
		go func(file agentfs.FileSource) {
			defer close(read.done)
			read.result, read.err = recognize(ctx, file)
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
	if err := files.ValidateFileSource(ctx, source, 0); err != nil {
		return zero, err
	}
	return read.result, nil
}
