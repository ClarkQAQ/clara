package agentfs

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"path"

	"clara/internal/selected/devices/cloud"
	"clara/internal/selected/storage/cloud"
	"clara/internal/selected/storage/cloud/agentfs/paths"
	"clara/internal/selected/storage/cloud/agentfs/remote"
	store "clara/internal/store/cloud"
	filestool "clara/pkg/tool/files"
	corefs "clara/pkg/tool/fs"
	"clara/pkg/util/errs"
)

type Files struct {
	CwdSource       func() string
	Store           *blob.Store
	Devices         *device.Service
	Account         string
	LocalRoot       string
	Cwd             string
	RemoteAllowed   bool
	PlainMountPaths bool
	moving          *movingSource
	WorkspaceOptions
}

var _ corefs.FS = Files{}

func (f Files) Tools() *fileTools {
	items := filestool.New(f)
	items.InstructionsSource = f.instructionRules
	return &fileTools{Files: items, storage: f}
}

func (f Files) namespace() Namespace {
	return Namespace{Store: f.Store, Account: f.Account, Root: f.LocalRoot, WorkspaceOptions: f.WorkspaceOptions}
}

func (f Files) cwd() string {
	if f.CwdSource != nil {
		return f.CwdSource()
	}
	return f.Cwd
}

func (f Files) projectRoot() string {
	if f.ProjectID == "" {
		return ""
	}
	return f.LocalRoot
}

func (f Files) ResolvePath(value string) (corefs.Path, error) {
	if mounted, ok := paths.Mounted(value); ok {
		if !f.RemoteAllowed {
			return "", fs.ErrPermission
		}
		value = mounted.String()
	}
	target, err := ResolveWorkspace(value, f.cwd(), f.projectRoot())
	if err != nil {
		return "", err
	}
	switch target.Scheme {
	case "ssh", "sftp", "device", "container":
		if !f.RemoteAllowed {
			return "", fs.ErrPermission
		}
		return target.remotePath(target.Path), nil
	case "local":
		return f.accountPath(target.Path), nil
	default:
		return "", fmt.Errorf("unsupported file workspace")
	}
}

func (f Files) accountPath(name string) corefs.Path {
	if !f.RemoteAllowed || f.PlainMountPaths && name != "/" {
		return corefs.Path(name)
	}
	return corefs.Path(paths.Mount("local", "", name))
}

var ErrWorkspaceUnavailable = errors.New("workspace unavailable. Pass a full file URI under " + DefaultCwd + " or a connected host URI as shell cwd")

func workspaceError(err error) error {
	if errors.Is(err, device.ErrSSHDisabled) {
		return ErrWorkspaceUnavailable
	}
	return err
}

func (t Target) DeviceFiles(ctx context.Context, devices *device.Service, account string) (corefs.FS, func() error, error) {
	files, close, err := remote.Files(ctx, devices, account, t.Scheme, t.Alias)
	return files, close, workspaceError(err)
}

func (t Target) remotePath(name string) corefs.Path {
	return corefs.Path(paths.Mount(t.Scheme, t.Alias, name))
}

func (t Target) instructionRoot() corefs.Path {
	// A Windows drive is a root of its own. The bare device root uses the home drive.
	if t.Scheme == "device" && len(t.Path) >= 3 && t.Path[2] == ':' && (len(t.Path) == 3 || t.Path[3] == '/') {
		return t.remotePath(t.Path[:3])
	}
	return t.remotePath("/")
}

func (f Files) target(value corefs.Path) (Target, error) {
	canonical, err := f.ResolvePath(value.String())
	if err != nil {
		return Target{}, err
	}
	if t, ok := paths.Mounted(canonical.String()); ok {
		return Target(t), nil
	}
	return Target{Scheme: "local", Path: canonical.String()}, nil
}

// MutationKey keeps local aliases for the same account in a single queue.
func (f Files) MutationKey(value corefs.Path) (string, error) {
	target, err := f.target(value)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%p\x00%s\x00%s", f.Store, f.Account, target.String()), nil
}

func (f Files) instructionRules(ctx context.Context, name corefs.Path) (string, error) {
	target, err := f.target(name)
	if err != nil {
		return "", err
	}
	if target.Scheme != "local" {
		return corefs.InstructionsFrom(ctx, f, target.instructionRoot(), name)
	}
	root := f.namespace().workspacePath()
	if !pathIn(target.Path, root) {
		return "", nil
	}
	return corefs.InstructionsFrom(ctx, f, f.accountPath(root), name)
}

func (n Namespace) workspacePath() string {
	if n.ProjectID != "" {
		return ProjectPath(n.Root)
	}
	return MountRoot
}

func (f Files) workspaceRoot(name corefs.Path) (corefs.Path, error) {
	target, err := f.target(name)
	if err != nil {
		return "", err
	}
	if target.Scheme != "local" {
		return target.remotePath("/"), nil
	}
	return f.accountPath("/"), nil
}

func access[T any](ctx context.Context, f Files, value corefs.Path,
	local func(string) (T, error),
	remote func(corefs.FS, Target) (T, error),
) (T, error) {
	var zero T
	target, err := f.target(value)
	if err != nil {
		return zero, err
	}
	if target.Scheme == "local" {
		value, err := local(target.Path)
		return value, localFileError(err)
	}
	files, close, err := target.DeviceFiles(ctx, f.Devices, f.Account)
	if err != nil {
		return zero, err
	}
	defer close()
	return remote(files, target)
}

func localFileError(err error) error {
	var size *blob.FileSizeError
	switch {
	case errors.As(err, &size):
		return errs.Wrap(errs.CodeInvalidArgument, size.Error(), err)
	case errors.Is(err, fs.ErrNotExist):
		return errs.Wrap(errs.CodeNotFound, "path not found", err)
	case errors.Is(err, fs.ErrExist):
		return errs.Wrap(errs.CodeConflict, "path already exists", err)
	case errors.Is(err, blob.ErrVersionConflict):
		return errs.Wrap(errs.CodeConflict, "file changed after it was read", err)
	case errors.Is(err, fs.ErrPermission):
		return errs.Wrap(errs.CodeForbidden, "permission denied", err)
	case errors.Is(err, fs.ErrInvalid):
		return errs.Wrap(errs.CodeInvalidArgument, "invalid filesystem operation", err)
	default:
		return err
	}
}

func (f Files) entry(value blob.Entry) corefs.Entry {
	return corefs.Entry{Path: f.accountPath(value.Path), Name: path.Base(value.Path), Size: value.Size,
		Mode: value.Mode, ModTime: value.Modified, IsDir: value.Mode.IsDir()}
}

func (f Files) Stat(ctx context.Context, value corefs.Path) (corefs.Entry, error) {
	entry, err := access(ctx, f, value, func(name string) (corefs.Entry, error) {
		if f.moving != nil && name == f.moving.root {
			item := f.moving.Root()
			item.Path = name
			return f.entry(item), nil
		}
		item, err := f.namespace().Stat(ctx, name)
		return f.entry(item), err
	}, func(files corefs.FS, target Target) (corefs.Entry, error) {
		item, err := files.Stat(ctx, corefs.Path(target.Path))
		item.Path = target.remotePath(item.Path.String())
		return item, err
	})
	entry.ModTime = inTimezone(ctx, entry.ModTime)
	return entry, err
}

func (f Files) ReadDir(ctx context.Context, value corefs.Path) ([]corefs.Entry, error) {
	return access(ctx, f, value, func(name string) ([]corefs.Entry, error) {
		list, err := f.namespace().List(ctx, name)
		out := make([]corefs.Entry, 0, len(list))
		for _, item := range list {
			out = append(out, f.entry(item))
		}
		return out, err
	}, func(files corefs.FS, target Target) ([]corefs.Entry, error) {
		list, err := files.ReadDir(ctx, corefs.Path(target.Path))
		for i := range list {
			list[i].Path = target.remotePath(list[i].Path.String())
		}
		return list, err
	})
}

func (f Files) Open(ctx context.Context, value corefs.Path) (io.ReadCloser, error) {
	target, err := f.target(value)
	if err != nil {
		return nil, err
	}
	if target.Scheme == "local" {
		if f.moving != nil {
			if relative, ok := WorkspaceName(f.moving.root, target.Path); ok {
				content, err := f.moving.Download(ctx, relative)
				if err != nil {
					return nil, localFileError(err)
				}
				reader, err := f.Store.OpenScanFile(ctx, content)
				return reader, localFileError(err)
			}
		}
		if ctx.Value(editRevisionsKey{}) != nil {
			body, err := f.readLocalFile(ctx, target.Path)
			if err != nil {
				return nil, localFileError(err)
			}
			return io.NopCloser(bytes.NewReader(body)), nil
		}
		content, err := f.namespace().DownloadMetadata(ctx, target.Path)
		if err != nil {
			return nil, localFileError(err)
		}
		reader, err := f.Store.OpenScanFile(ctx, content)
		if err != nil {
			return nil, localFileError(err)
		}
		return &storedReader{ReadCloser: reader, ctx: ctx, store: f.Store, content: content}, nil
	}
	files, disconnect, err := target.DeviceFiles(ctx, f.Devices, f.Account)
	if err != nil {
		return nil, err
	}
	file, err := files.Open(ctx, corefs.Path(target.Path))
	if err != nil {
		_ = disconnect()
		return nil, err
	}
	reader := remoteFileReader{ReadCloser: file, disconnect: disconnect}
	if seeker, ok := file.(io.Seeker); ok {
		return struct {
			remoteFileReader
			io.Seeker
		}{reader, seeker}, nil
	}
	return reader, nil
}

type remoteFileReader struct {
	io.ReadCloser
	disconnect func() error
}

func (r remoteFileReader) Close() error {
	return errors.Join(r.ReadCloser.Close(), r.disconnect())
}

func (f Files) readLocalFile(ctx context.Context, name string) ([]byte, error) {
	body, revision, err := f.namespace().readVersion(ctx, name)
	if revisions, _ := ctx.Value(editRevisionsKey{}).(editRevisions); revisions != nil && err == nil && revision != "" {
		revisions[name] = editSource{revision: revision, body: body}
	}
	return body, err
}

func (f Files) ReadFile(ctx context.Context, value corefs.Path, limit int64) ([]byte, error) {
	maxBytes := f.Store.MaxUploadBytes()
	return access(ctx, f, value, func(name string) ([]byte, error) {
		body, err := f.readLocalFile(ctx, name)
		if int64(len(body)) > maxBytes || limit > 0 && int64(len(body)) > limit {
			return nil, fmt.Errorf("file exceeds read limit")
		}
		return body, err
	}, func(files corefs.FS, target Target) ([]byte, error) {
		if limit <= 0 || limit > maxBytes {
			// CheckFile needs the first excess byte to distinguish a full file from a prefix.
			limit = maxBytes + 1
		}
		body, err := files.ReadFile(ctx, corefs.Path(target.Path), limit)
		if err == nil {
			if err := f.Store.CheckFile(body); err != nil {
				return nil, err
			}
		}
		return body, err
	})
}

func (f Files) ReadAt(ctx context.Context, value corefs.Path, offset, limit int64) ([]byte, error) {
	if offset < 0 || limit < 0 {
		return nil, fs.ErrInvalid
	}
	return access(ctx, f, value, func(name string) ([]byte, error) {
		content, err := f.namespace().DownloadMetadata(ctx, name)
		if err != nil {
			return nil, err
		}
		return f.Store.ReadScanRange(ctx, content, offset, limit)
	}, func(files corefs.FS, target Target) ([]byte, error) {
		return files.ReadAt(ctx, corefs.Path(target.Path), offset, limit)
	})
}

func (f Files) WriteFile(ctx context.Context, value corefs.Path, body []byte, options corefs.WriteOptions) (corefs.Entry, error) {
	return f.writeFile(ctx, value, body, nil, options)
}

func (f Files) WriteStream(ctx context.Context, value corefs.Path, reader io.Reader, options corefs.WriteOptions) (corefs.Entry, error) {
	return f.writeFile(ctx, value, nil, reader, options)
}

func (f Files) writeFile(ctx context.Context, value corefs.Path, body []byte, reader io.Reader, options corefs.WriteOptions) (corefs.Entry, error) {
	return access(ctx, f, value, func(name string) (corefs.Entry, error) {
		if options.Mode == 0 {
			options.Mode = 0644
		}
		var revision string
		if revisions, _ := ctx.Value(editRevisionsKey{}).(editRevisions); options.Overwrite {
			revision = revisions[name].revision
		}
		err := f.namespace().write(ctx, name, body, reader, options, revision)
		if err != nil {
			return corefs.Entry{}, err
		}
		item, err := f.namespace().Stat(ctx, name)
		return f.entry(item), err
	}, func(files corefs.FS, target Target) (corefs.Entry, error) {
		var item corefs.Entry
		var err error
		if reader != nil {
			item, err = corefs.WriteStream(ctx, files, corefs.Path(target.Path), reader, options)
			if err == nil {
				store.MarkCommittedChange(ctx)
			}
		} else {
			item, err = writeRemoteFile(ctx, files, corefs.Path(target.Path), body, options)
		}
		item.Path = target.remotePath(item.Path.String())
		return item, err
	})
}

func writeRemoteFile(ctx context.Context, files corefs.FS, name corefs.Path, body []byte, options corefs.WriteOptions) (corefs.Entry, error) {
	if !store.TrackingCommittedChanges(ctx) {
		return files.WriteFile(ctx, name, body, options)
	}
	changed := !options.Overwrite
	var before corefs.Entry
	var existed bool
	if options.Overwrite {
		var err error
		before, err = files.Stat(ctx, name)
		existed = err == nil
		switch {
		case errs.IsCode(err, errs.CodeNotFound):
			changed = true
		case existed && before.Size != int64(len(body)):
			changed = true
		case existed && !before.IsDir && len(body) > 0:
			previous, err := files.ReadFile(ctx, name, int64(len(body)))
			changed = err == nil && !bytes.Equal(previous, body)
		}
	}
	item, err := files.WriteFile(ctx, name, body, options)
	if err == nil && (changed || existed && (before.Mode != item.Mode || before.IsLink != item.IsLink)) {
		store.MarkCommittedChange(ctx)
	}
	return item, err
}

func (f Files) MkdirAll(ctx context.Context, value corefs.Path, mode fs.FileMode) error {
	_, err := access(ctx, f, value, func(name string) (struct{}, error) {
		return struct{}{}, f.namespace().Mkdir(ctx, name, mode, true)
	}, func(files corefs.FS, target Target) (struct{}, error) {
		name := corefs.Path(target.Path)
		var missing bool
		if store.TrackingCommittedChanges(ctx) {
			_, err := files.Stat(ctx, name)
			missing = errs.IsCode(err, errs.CodeNotFound)
		}
		err := files.MkdirAll(ctx, name, mode)
		if err == nil && missing {
			store.MarkCommittedChange(ctx)
		}
		return struct{}{}, err
	})
	return err
}

func (f Files) Remove(ctx context.Context, value corefs.Path, options corefs.RemoveOptions) error {
	_, err := access(ctx, f, value, func(name string) (struct{}, error) {
		return struct{}{}, f.namespace().Remove(ctx, name, options.Recursive)
	}, func(files corefs.FS, target Target) (struct{}, error) {
		err := files.Remove(ctx, corefs.Path(target.Path), options)
		if err == nil {
			store.MarkCommittedChange(ctx)
		}
		return struct{}{}, err
	})
	return err
}
