package files

import (
	"context"
	"fmt"
	"io"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"sync"

	"clara/pkg/tool"
	"clara/pkg/tool/fs"
	"clara/pkg/util/errs"
)

func (s *Files) Write() tool.Tool {
	type input struct {
		Path    string `json:"path" description:"file path"`
		Content string `json:"content" description:"complete file content"`
	}
	return tool.Func(tool.Definition{
		Name: "write", Description: "Write a complete file, creating parent directories and overwriting any existing content. Use for new files and complete rewrites.",
		Effects: []tool.Effect{tool.EffectWrite}, OutputSchema: tool.TextSchema(),
	}, func(ctx context.Context, in input) (tool.Result, error) {
		target, err := s.filePath(in.Path)
		if err != nil {
			return tool.ErrorResult(err.Error()), nil
		}
		unlock, err := s.lockFile(ctx, target)
		if err != nil {
			return tool.ErrorResult(err.Error()), nil
		}
		defer unlock()
		if _, err := s.rulesFor(ctx, target, false); err != nil {
			return tool.ErrorResult(err.Error()), nil
		}
		change := taskEdit{to: target.String(), after: in.Content}
		entry, err := s.service.FS.Stat(ctx, target)
		switch {
		case err == nil:
			if !entry.Mode.IsRegular() && !entry.IsLink || entry.IsDir {
				return tool.ErrorResult("Path is not a file."), nil
			}
			change.from = target.String()
			change.before, err = s.readFile(ctx, target)
			if err != nil {
				return tool.ErrorResult(err.Error()), nil
			}
		case !missingFile(err):
			return tool.ErrorResult(err.Error()), nil
		}
		if _, err := s.service.Write(ctx, target, []byte(in.Content), entry.Mode.Perm()); err != nil {
			return tool.ErrorResult(err.Error()), nil
		}
		if err := ctx.Err(); err != nil {
			return tool.Result{}, err
		}
		trackTaskEdit(ctx, change)
		return tool.TextResult(fmt.Sprintf("Successfully wrote to %s", in.Path)), nil
	})
}

func missingFile(err error) bool {
	return fs.IsNotExist(err) || errs.IsCode(err, errs.CodeNotFound)
}

func (s *Files) readFile(ctx context.Context, target fs.Path) (string, error) {
	file, err := s.service.FS.Open(ctx, target)
	if err != nil {
		return "", err
	}
	defer file.Close()
	data, err := io.ReadAll(file)
	if err != nil {
		return "", err
	}
	return string(data), ctx.Err()
}

// Coordinate tools from different sessions and tasks that can share a file.
type fileQueue struct {
	turn  chan struct{}
	users int
}

type mutationKey struct {
	storage any
	path    fs.Path
}

var fileQueues = struct {
	sync.Mutex
	paths map[mutationKey]*fileQueue
}{paths: make(map[mutationKey]*fileQueue)}

func (s *Files) lockFile(ctx context.Context, target fs.Path) (func(), error) {
	key := mutationKey{path: target}
	switch storage := s.service.FS.(type) {
	case interface{ MutationKey(fs.Path) (string, error) }:
		value, err := storage.MutationKey(target)
		if err != nil {
			return nil, err
		}
		key.path = fs.Path(value)
	case interface {
		RealPath(context.Context, fs.Path) (fs.Path, error)
	}:
		resolved, err := storage.RealPath(ctx, target)
		if err != nil {
			return nil, err
		}
		key.path = resolved
		if runtime.GOOS == "windows" {
			key.path = fs.Path(strings.ToLower(resolved.String()))
		}
	case interface{ Root() string }:
		key.path = fs.Path(filepath.ToSlash(filepath.Join(storage.Root(), target.String())))
	default:
		if reflect.ValueOf(storage).Comparable() {
			key.storage = storage
		}
	}
	fileQueues.Lock()
	queue := fileQueues.paths[key]
	if queue == nil {
		queue = &fileQueue{turn: make(chan struct{}, 1)}
		fileQueues.paths[key] = queue
	}
	queue.users++
	fileQueues.Unlock()
	leave := func() {
		fileQueues.Lock()
		queue.users--
		if queue.users == 0 {
			delete(fileQueues.paths, key)
		}
		fileQueues.Unlock()
	}
	select {
	case <-ctx.Done():
		leave()
		return nil, ctx.Err()
	case queue.turn <- struct{}{}:
		unlock := func() { <-queue.turn; leave() }
		if err := ctx.Err(); err != nil {
			unlock()
			return nil, err
		}
		return unlock, nil
	}
}
