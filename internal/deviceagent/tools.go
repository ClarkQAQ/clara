package deviceagent

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"clara/pkg/appwire"
	"clara/pkg/tool"
	corefs "clara/pkg/tool/fs"
	"clara/pkg/tool/fs/host"
	"clara/pkg/util/errs"
	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
)

func serveConnection(parent context.Context, conn *websocket.Conn, enabled func(bool)) error {
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	files, err := host.New(home)
	if err != nil {
		return err
	}
	ctx, stop := context.WithCancel(parent)
	var calls sync.WaitGroup
	defer calls.Wait()
	defer stop()
	conn.SetReadLimit(2 * appwire.DesktopChunkSize)
	hello := appwire.DesktopHello{
		FileTransfers: true, VerifiedRemoval: true, Terminals: true, OutputChunks: true,
		Home: devicePath(corefs.Path(filepath.ToSlash(home))), Shell: tool.LocalShellName(),
	}
	if err := wsjson.Write(ctx, conn, hello); err != nil {
		return err
	}
	var mu sync.Mutex
	active := make(map[uint64]context.CancelFunc)
	terminalFrames := make(map[uint64][]byte)
	uploads := make(map[uint64]*io.PipeWriter)
	cancelUpload := func(id uint64) {
		if w := uploads[id]; w != nil {
			_ = w.CloseWithError(context.Canceled)
			delete(uploads, id)
		}
	}
	cancelUploads := func() {
		for id := range uploads {
			cancelUpload(id)
		}
	}
	defer cancelUploads()
	var ready bool
	for {
		var r appwire.DesktopRequest
		if err := wsjson.Read(ctx, conn, &r); err != nil {
			return err
		}
		switch r.Method {
		case "state":
			ready = r.Enabled
			if !ready {
				clear(terminalFrames)
				cancelUploads()
				mu.Lock()
				for _, cancel := range active {
					cancel()
				}
				mu.Unlock()
			}
			enabled(ready)
			continue
		case "cancel":
			delete(terminalFrames, r.ID)
			cancelUpload(r.ID)
			mu.Lock()
			if cancel := active[r.ID]; cancel != nil {
				cancel()
			}
			mu.Unlock()
			continue
		}
		if !ready || r.ID == 0 {
			return errors.New("unexpected device request")
		}
		var upload *io.PipeReader
		if r.Method == "write" {
			if w := uploads[r.ID]; w != nil {
				if len(r.Data) > 0 {
					_, _ = w.Write(r.Data)
				}
				if !r.More {
					delete(uploads, r.ID)
					_ = w.Close()
				}
				continue
			}
			if r.More {
				upload, uploads[r.ID] = io.Pipe()
			}
		}
		if r.Method == "terminal" || r.Method == "terminal.read" {
			if r.More {
				terminalFrames[r.ID] = append(terminalFrames[r.ID], r.Data...)
				continue
			}
			if previous, ok := terminalFrames[r.ID]; ok {
				r.Data = append(previous, r.Data...)
				delete(terminalFrames, r.ID)
			}
		}
		callCtx, cancel := context.WithCancel(ctx)
		mu.Lock()
		active[r.ID] = cancel
		mu.Unlock()
		calls.Go(func() {
			defer cancel()
			var response appwire.DesktopResponse
			var err error
			if upload != nil {
				response, err = writeUpload(callCtx, files, r, upload)
			} else {
				response, err = execute(callCtx, files, r, func(part appwire.DesktopResponse) error {
					return wsjson.Write(ctx, conn, part)
				})
			}
			mu.Lock()
			delete(active, r.ID)
			mu.Unlock()
			if callCtx.Err() != nil {
				return
			}
			response.ID = r.ID
			if err != nil {
				response.Error, response.Code = err.Error(), errs.CodeOf(err)
				response.OutcomeUnknown = errors.Is(err, corefs.ErrOutcomeUnknown)
				if e, ok := errors.AsType[*errs.Error](err); ok && !response.OutcomeUnknown {
					response.Error = e.Message
				}
			}
			if wsjson.Write(ctx, conn, response) != nil {
				stop()
			}
		})
	}
}

func writeUpload(ctx context.Context, files *host.FS, r appwire.DesktopRequest, pipe *io.PipeReader) (appwire.DesktopResponse, error) {
	defer pipe.Close()
	reader := io.MultiReader(bytes.NewReader(r.Data), pipe)
	entry, err := files.WriteStream(ctx, hostPath(r.Path), reader, corefs.WriteOptions{Mode: r.Mode, CreateDirs: r.CreateDirs, Overwrite: r.Overwrite})
	if err != nil {
		// Consume the rest of this request before responding, even if opening the file failed.
		_, _ = io.Copy(io.Discard, pipe)
		return appwire.DesktopResponse{}, err
	}
	entry.Path = r.Path
	return appwire.DesktopResponse{Entry: &entry}, nil
}

// URI paths always start with a slash. On Windows the drive is the first segment.
func devicePath(p corefs.Path) string {
	if runtime.GOOS == "windows" && !strings.HasPrefix(string(p), "/") {
		return "/" + string(p)
	}
	return string(p)
}

func hostPath(p corefs.Path) corefs.Path {
	if runtime.GOOS == "windows" && len(p) >= 3 && p[0] == '/' && p[2] == ':' {
		p = p[1:]
		if len(p) == 2 {
			p += "/"
		}
	}
	return p
}

func execute(ctx context.Context, files *host.FS, r appwire.DesktopRequest, emit func(appwire.DesktopResponse) error) (appwire.DesktopResponse, error) {
	var result appwire.DesktopResponse
	var err error
	path := hostPath(r.Path)
	switch r.Method {
	case "stat", "write":
		var entry corefs.Entry
		if r.Method == "stat" {
			entry, err = files.Stat(ctx, path)
		} else {
			entry, err = files.WriteFile(ctx, path, r.Data, corefs.WriteOptions{Mode: r.Mode, CreateDirs: r.CreateDirs, Overwrite: r.Overwrite})
		}
		entry.Path = r.Path
		result.Entry = &entry
	case "list", "list.stream":
		parent := strings.TrimSuffix(r.Path.String(), "/")
		err = files.ReadDirBatches(ctx, path, func(entries []corefs.Entry) error {
			for i := range entries {
				entries[i].Path = corefs.Path(parent + "/" + entries[i].Name)
			}
			if r.Method == "list" {
				result.Entries = append(result.Entries, entries...)
				return nil
			}
			if err := emit(appwire.DesktopResponse{ID: r.ID, Offset: result.Offset, Entries: entries, More: true}); err != nil {
				return err
			}
			result.Offset += int64(len(entries))
			return nil
		})
	case "realpath":
		var resolved corefs.Path
		resolved, err = files.RealPath(ctx, path)
		result.Entry = &corefs.Entry{Path: corefs.Path(devicePath(resolved))}
	case "mkdir.single":
		err = files.Mkdir(ctx, path, r.Mode)
	case "rename.exclusive":
		err = files.RenameNoReplace(ctx, path, hostPath(r.To))
	case "read":
		result.Data, err = files.ReadAt(ctx, path, r.Offset, min(r.Limit, appwire.DesktopChunkSize))
	case "mkdir":
		err = files.MkdirAll(ctx, path, r.Mode)
	case "remove":
		err = files.Remove(ctx, path, corefs.RemoveOptions{Recursive: r.Recursive})
	case "remove.verified":
		if r.Expected == nil {
			return result, errs.New(errs.CodeInvalidArgument, "missing source metadata for verified removal")
		}
		err = files.RemoveVerified(ctx, path, *r.Expected)
	case "rename":
		err = files.Rename(ctx, path, hostPath(r.To))
	case "terminal", "terminal.read":
		var req tool.TerminalRequest
		if err := json.Unmarshal(r.Data, &req); err != nil {
			return result, err
		}
		if r.Method == "terminal.read" && req.Op != "read" {
			return result, errs.New(errs.CodeInvalidArgument, "invalid terminal request")
		}
		if req.Op == "open" {
			dir, err := files.ResolvePath(string(hostPath(corefs.Path(req.Cwd))))
			if err != nil {
				return result, err
			}
			req.Cwd = filepath.FromSlash(string(dir))
		}
		reply, err := tool.LocalTerminals("")(ctx, req)
		if err != nil {
			return result, err
		}
		data, err := json.Marshal(reply)
		if err != nil {
			return result, err
		}
		if err := streamDesktopOutput(r.ID, &result, data, emit); err != nil {
			return result, err
		}
	case "exec":
		if !r.OutputChunks {
			return result, errs.New(errs.CodeUnsupported, "Command not started. Update Clara Cloud to support chunked output.")
		}
		dir, resolveErr := files.ResolvePath(string(path))
		if resolveErr != nil {
			return result, resolveErr
		}
		process, startErr := tool.NewLocal().Start(ctx, tool.Spec{
			Command: r.Command, OneShot: true, Workdir: filepath.FromSlash(string(dir)), Env: r.Env, Timeout: r.Timeout, MaxOutput: r.MaxOutput,
		})
		if startErr != nil {
			return result, startErr
		}
		defer process.Close()
		for {
			poll, pollErr := process.Poll(ctx, time.Second)
			if err := streamDesktopOutput(r.ID, &result, []byte(poll.Output), emit); err != nil {
				return result, err
			}
			if pollErr != nil {
				return result, pollErr
			}
			if !poll.Running {
				result.ExitCode, result.TimedOut = poll.ExitCode, poll.TimedOut
				if poll.TimedOut {
					result.ShellExitAfter = poll.ShellExitAfter
				}
				break
			}
		}
	default:
		err = errs.ErrUnsupported
	}
	return result, err
}

func streamDesktopOutput(id uint64, result *appwire.DesktopResponse, data []byte, emit func(appwire.DesktopResponse) error) error {
	for len(data) > 0 {
		n := min(len(data), appwire.DesktopChunkSize)
		if err := emit(appwire.DesktopResponse{ID: id, Data: data[:n], Offset: result.Offset, More: true}); err != nil {
			return err
		}
		result.Offset += int64(n)
		data = data[n:]
	}
	return nil
}
