package desktop

import (
	"context"
	"io"
	"io/fs"

	"clara/pkg/appwire"
	corefs "clara/pkg/tool/fs"
	"clara/pkg/util/errs"
)

// Files adapts a negotiated desktop connection to the shared filesystem API.
// Call must stay bound to that connection for the lifetime of this adapter.
type Files struct {
	Hello appwire.DesktopHello
	Call  func(context.Context, appwire.DesktopRequest, io.Reader) (appwire.DesktopResponse, error)
}

func (l *Files) call(ctx context.Context, req appwire.DesktopRequest) (appwire.DesktopResponse, error) {
	return l.Call(ctx, req, nil)
}

func (l *Files) entry(ctx context.Context, request appwire.DesktopRequest) (corefs.Entry, error) {
	return entry(l.call(ctx, request))
}

func entry(r appwire.DesktopResponse, err error) (corefs.Entry, error) {
	if err != nil {
		return corefs.Entry{}, err
	}
	if r.Entry == nil {
		return corefs.Entry{}, errs.New(errs.CodeInternal, "missing device file metadata")
	}
	return *r.Entry, nil
}

func (l *Files) Stat(ctx context.Context, p corefs.Path) (corefs.Entry, error) {
	return l.entry(ctx, appwire.DesktopRequest{Method: "stat", Path: p})
}

func (l *Files) ReadDir(ctx context.Context, p corefs.Path) ([]corefs.Entry, error) {
	method := "list"
	if l.Hello.FileTransfers {
		method = "list.stream"
	}
	r, err := l.call(ctx, appwire.DesktopRequest{Method: method, Path: p})
	return r.Entries, err
}

type reader struct {
	ctx    context.Context
	link   *Files
	path   corefs.Path
	offset int64
	buf    []byte
	eof    bool
}

func (r *reader) Close() error { return nil }

func (r *reader) Seek(offset int64, whence int) (int64, error) {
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

func (r *reader) Read(b []byte) (int, error) {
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

func (l *Files) Open(ctx context.Context, p corefs.Path) (io.ReadCloser, error) {
	entry, err := l.Stat(ctx, p)
	if err != nil {
		return nil, err
	}
	if entry.IsDir {
		return nil, fs.ErrInvalid
	}
	return &reader{ctx: ctx, link: l, path: p}, nil
}

func (l *Files) ReadFile(ctx context.Context, p corefs.Path, limit int64) ([]byte, error) {
	if limit <= 0 {
		return io.ReadAll(&reader{ctx: ctx, link: l, path: p})
	}
	return l.ReadAt(ctx, p, 0, limit)
}

func (l *Files) ReadAt(ctx context.Context, p corefs.Path, offset, limit int64) ([]byte, error) {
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

func (l *Files) WriteFile(ctx context.Context, p corefs.Path, data []byte, o corefs.WriteOptions) (corefs.Entry, error) {
	return l.entry(ctx, appwire.DesktopRequest{Method: "write", Path: p, Data: data, Mode: o.Mode, CreateDirs: o.CreateDirs, Overwrite: o.Overwrite})
}

func (l *Files) WriteStream(ctx context.Context, p corefs.Path, body io.Reader, o corefs.WriteOptions) (corefs.Entry, error) {
	response, err := l.Call(ctx, appwire.DesktopRequest{Method: "write", Path: p, Mode: o.Mode, CreateDirs: o.CreateDirs, Overwrite: o.Overwrite}, body)
	return entry(response, err)
}

func (l *Files) RealPath(ctx context.Context, p corefs.Path) (corefs.Path, error) {
	if !l.Hello.FileTransfers {
		return p, nil
	}
	e, err := l.entry(ctx, appwire.DesktopRequest{Method: "realpath", Path: p})
	return e.Path, err
}

func (l *Files) Mkdir(ctx context.Context, p corefs.Path, mode fs.FileMode) error {
	if err := CheckTransfer(l, false); err != nil {
		return err
	}
	_, err := l.call(ctx, appwire.DesktopRequest{Method: "mkdir.single", Path: p, Mode: mode})
	return err
}

func (l *Files) RenameNoReplace(ctx context.Context, from, to corefs.Path) error {
	if err := CheckTransfer(l, false); err != nil {
		return err
	}
	_, err := l.call(ctx, appwire.DesktopRequest{Method: "rename.exclusive", Path: from, To: to})
	return err
}

// CheckTransfer checks the negotiated capabilities of the pinned connection without sending a request.
func CheckTransfer(files corefs.FS, removeSource bool) error {
	link, ok := files.(*Files)
	if !ok || !link.Hello.FileTransfers || removeSource && !link.Hello.VerifiedRemoval {
		return errs.New(errs.CodeUnsupported, "Update Clara Code on the device and restart the connector to support this file operation.")
	}
	return nil
}

func (l *Files) MkdirAll(ctx context.Context, p corefs.Path, mode fs.FileMode) error {
	_, err := l.call(ctx, appwire.DesktopRequest{Method: "mkdir", Path: p, Mode: mode})
	return err
}

func (l *Files) Remove(ctx context.Context, p corefs.Path, o corefs.RemoveOptions) error {
	_, err := l.call(ctx, appwire.DesktopRequest{Method: "remove", Path: p, Recursive: o.Recursive})
	return err
}

func (l *Files) RemoveVerified(ctx context.Context, p corefs.Path, expected corefs.Removal) error {
	if err := CheckTransfer(l, true); err != nil {
		return err
	}
	_, err := l.call(ctx, appwire.DesktopRequest{Method: "remove.verified", Path: p, Expected: &expected})
	return err
}

func (l *Files) Rename(ctx context.Context, from, to corefs.Path) error {
	_, err := l.call(ctx, appwire.DesktopRequest{Method: "rename", Path: from, To: to})
	return err
}
