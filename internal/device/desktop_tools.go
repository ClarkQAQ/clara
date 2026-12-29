package device

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"io/fs"

	"clara/internal/apperror"
	"clara/pkg/appwire"
	"clara/pkg/codemode"
	"clara/pkg/tool"
	corefs "clara/pkg/tool/fs"
	"clara/pkg/util/errs"
)

func (s *Service) desktop(ctx context.Context, account, id string) (*desktopLink, error) {
	if s != nil {
		if l := s.desktops.lookup(desktopKey{account, id}); l != nil {
			if expected := desktopSession(ctx, id); expected != "" && l.session != expected {
				return nil, desktopFailure(ctx, id, DesktopSessionChanged, errors.New("the original device login changed"))
			}
			return l, nil
		}
	}
	return nil, desktopFailure(ctx, id, DesktopNotDispatched, errOffline)
}

func (s *Service) DesktopCommand(ctx context.Context, account, id string, spec tool.Spec) (tool.CommandResult, error) {
	link, err := s.desktop(ctx, account, id)
	if err != nil {
		return tool.CommandResult{}, err
	}
	if !link.hello.OutputChunks {
		// An incompatible connection cannot recover by waiting for the device.
		return tool.CommandResult{}, errs.New(errs.CodeUnsupported, "Command not sent. Update Clara Code on the device and restart the connector to support chunked output.")
	}
	r, err := link.call(ctx, appwire.DesktopRequest{Method: "exec", OutputChunks: true, Path: corefs.Path(spec.Workdir),
		Command: spec.Command, Env: spec.Env, Timeout: spec.Timeout, MaxOutput: spec.MaxOutput})
	return tool.CommandResult{Output: r.Output, ExitCode: r.ExitCode, TimedOut: r.TimedOut, ShellExitAfter: r.ShellExitAfter, StreamError: r.StreamError}, err
}

// DesktopFiles pins a file operation to one connection, even across a reconnect.
func (s *Service) DesktopFiles(ctx context.Context, account, id string) (corefs.FS, func() error, error) {
	link, err := s.desktop(ctx, account, id)
	if err != nil {
		return nil, nil, err
	}
	return link, func() error { return nil }, nil
}

func (l *desktopLink) entry(ctx context.Context, request appwire.DesktopRequest) (corefs.Entry, error) {
	return desktopEntry(l.call(ctx, request))
}

func desktopEntry(r appwire.DesktopResponse, err error) (corefs.Entry, error) {
	if err != nil {
		return corefs.Entry{}, err
	}
	if r.Entry == nil {
		return corefs.Entry{}, errs.New(errs.CodeInternal, "missing device file metadata")
	}
	return *r.Entry, nil
}

func (l *desktopLink) Stat(ctx context.Context, p corefs.Path) (corefs.Entry, error) {
	return l.entry(ctx, appwire.DesktopRequest{Method: "stat", Path: p})
}

func (l *desktopLink) ReadDir(ctx context.Context, p corefs.Path) ([]corefs.Entry, error) {
	method := "list"
	if l.hello.FileTransfers {
		method = "list.stream"
	}
	r, err := l.call(ctx, appwire.DesktopRequest{Method: method, Path: p})
	return r.Entries, err
}

type desktopReader struct {
	ctx    context.Context
	link   *desktopLink
	path   corefs.Path
	offset int64
	buf    []byte
	eof    bool
}

func (r *desktopReader) Close() error { return nil }

func (r *desktopReader) Seek(offset int64, whence int) (int64, error) {
	switch whence {
	case io.SeekStart:
	case io.SeekCurrent:
		offset += r.offset
	case io.SeekEnd:
		entry, err := r.link.Stat(r.ctx, r.path)
		if err != nil {
			return 0, err
		}
		offset += entry.Size
	default:
		return 0, fs.ErrInvalid
	}
	if offset < 0 {
		return 0, fs.ErrInvalid
	}
	if offset >= r.offset && offset <= r.offset+int64(len(r.buf)) {
		r.buf = r.buf[offset-r.offset:]
	} else {
		r.buf = nil
		r.eof = false
	}
	r.offset = offset
	return offset, nil
}

func (r *desktopReader) Read(b []byte) (int, error) {
	if len(b) == 0 {
		return 0, nil
	}
	if len(r.buf) == 0 {
		if r.eof {
			return 0, io.EOF
		}
		chunk, err := r.link.call(r.ctx, appwire.DesktopRequest{Method: "read", Path: r.path, Offset: r.offset, Limit: appwire.DesktopChunkSize})
		if err != nil {
			return 0, err
		}
		r.buf = chunk.Data
		r.eof = len(r.buf) < appwire.DesktopChunkSize
		if len(r.buf) == 0 {
			return 0, io.EOF
		}
	}
	n := copy(b, r.buf)
	r.offset += int64(n)
	r.buf = r.buf[n:]
	return n, nil
}

func (l *desktopLink) Open(ctx context.Context, p corefs.Path) (io.ReadCloser, error) {
	entry, err := l.Stat(ctx, p)
	if err != nil {
		return nil, err
	}
	if entry.IsDir {
		return nil, fs.ErrInvalid
	}
	return &desktopReader{ctx: ctx, link: l, path: p}, nil
}

func (l *desktopLink) ReadFile(ctx context.Context, p corefs.Path, limit int64) ([]byte, error) {
	if limit <= 0 {
		return io.ReadAll(&desktopReader{ctx: ctx, link: l, path: p})
	}
	return l.ReadAt(ctx, p, 0, limit)
}

func (l *desktopLink) ReadAt(ctx context.Context, p corefs.Path, offset, limit int64) ([]byte, error) {
	if offset < 0 || limit < 0 {
		return nil, fs.ErrInvalid
	}
	var data []byte
	for limit > 0 {
		n := min(limit, appwire.DesktopChunkSize)
		r, err := l.call(ctx, appwire.DesktopRequest{Method: "read", Path: p, Offset: offset, Limit: n})
		if err != nil {
			return data, err
		}
		if int64(len(r.Data)) > n {
			return nil, fs.ErrInvalid
		}
		data = append(data, r.Data...)
		if int64(len(r.Data)) < n {
			break
		}
		offset += n
		limit -= n
	}
	return data, nil
}

func (l *desktopLink) WriteFile(ctx context.Context, p corefs.Path, data []byte, o corefs.WriteOptions) (corefs.Entry, error) {
	return l.entry(ctx, appwire.DesktopRequest{Method: "write", Path: p, Data: data, Mode: o.Mode, CreateDirs: o.CreateDirs, Overwrite: o.Overwrite})
}

func (l *desktopLink) WriteStream(ctx context.Context, p corefs.Path, body io.Reader, o corefs.WriteOptions) (corefs.Entry, error) {
	response, err := l.callReader(ctx, appwire.DesktopRequest{Method: "write", Path: p, Mode: o.Mode, CreateDirs: o.CreateDirs, Overwrite: o.Overwrite}, body)
	return desktopEntry(response, err)
}

func (l *desktopLink) RealPath(ctx context.Context, p corefs.Path) (corefs.Path, error) {
	if !l.hello.FileTransfers {
		return p, nil
	}
	e, err := l.entry(ctx, appwire.DesktopRequest{Method: "realpath", Path: p})
	return e.Path, err
}

func (l *desktopLink) Mkdir(ctx context.Context, p corefs.Path, mode fs.FileMode) error {
	if err := CheckDesktopTransfer(l, false); err != nil {
		return err
	}
	_, err := l.call(ctx, appwire.DesktopRequest{Method: "mkdir.single", Path: p, Mode: mode})
	return err
}

func (l *desktopLink) RenameNoReplace(ctx context.Context, from, to corefs.Path) error {
	if err := CheckDesktopTransfer(l, false); err != nil {
		return err
	}
	_, err := l.call(ctx, appwire.DesktopRequest{Method: "rename.exclusive", Path: from, To: to})
	return err
}

// CheckDesktopTransfer checks the negotiated capabilities of the pinned connection without sending a request.
func CheckDesktopTransfer(files corefs.FS, removeSource bool) error {
	link, ok := files.(*desktopLink)
	if !ok || !link.hello.FileTransfers || removeSource && !link.hello.VerifiedRemoval {
		return errs.New(errs.CodeUnsupported, "Update Clara Code on the device and restart the connector to support this file operation.")
	}
	return nil
}

func (l *desktopLink) MkdirAll(ctx context.Context, p corefs.Path, mode fs.FileMode) error {
	_, err := l.call(ctx, appwire.DesktopRequest{Method: "mkdir", Path: p, Mode: mode})
	return err
}

func (l *desktopLink) Remove(ctx context.Context, p corefs.Path, o corefs.RemoveOptions) error {
	_, err := l.call(ctx, appwire.DesktopRequest{Method: "remove", Path: p, Recursive: o.Recursive})
	return err
}

func (l *desktopLink) RemoveVerified(ctx context.Context, p corefs.Path, expected corefs.Removal) error {
	if err := CheckDesktopTransfer(l, true); err != nil {
		return err
	}
	_, err := l.call(ctx, appwire.DesktopRequest{Method: "remove.verified", Path: p, Expected: &expected})
	return err
}

func (l *desktopLink) Rename(ctx context.Context, from, to corefs.Path) error {
	_, err := l.call(ctx, appwire.DesktopRequest{Method: "rename", Path: from, To: to})
	return err
}

func (s *Service) DesktopTerminal(ctx context.Context, account, id string, req tool.TerminalRequest) (tool.TerminalFrame, error) {
	var reply tool.TerminalFrame
	if req.Op == "detach" {
		return reply, nil
	}
	link, err := s.desktop(ctx, account, id)
	if err != nil {
		return reply, err
	}
	if !link.hello.Terminals || !link.hello.OutputChunks {
		return reply, errs.New(errs.CodeUnsupported, "Interactive terminals require a newer Clara Code connector. Single commands remain available.")
	}
	method := "terminal"
	if req.Op == "read" {
		method = "terminal.read"
	}
	data, err := json.Marshal(req)
	if err != nil {
		return reply, err
	}
	response, err := link.call(ctx, appwire.DesktopRequest{Method: method, OutputChunks: true, Data: data})
	if err != nil {
		if detail, ok := apperror.Details(err); ok && detail.Reason == DesktopOutcomeUnknown {
			err = errors.Join(codemode.ErrUncertain, err)
		}
		return reply, err
	}
	err = json.Unmarshal([]byte(response.Output), &reply)
	return reply, err
}
