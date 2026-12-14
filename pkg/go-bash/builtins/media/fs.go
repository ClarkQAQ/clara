package media

import (
	"errors"
	"io/fs"
	"os"

	wasi "github.com/tetratelabs/wazero/experimental/sys"
	"github.com/tetratelabs/wazero/experimental/sysfs"
	"github.com/tetratelabs/wazero/sys"

	bashfs "clara/pkg/go-bash/fs"
)

// Each command gets a separate mount. Workspace writes can fail on Close,
// even when the guest has already reported a successful conversion.
type filesystem struct {
	wasi.UnimplementedFS
	base    bashfs.FileSystem
	pending map[string]bufferedOutput
	err     error
}

// MP4 faststart reopens its output while writing the trailer. Filesystems
// that publish on Close can expose the uncommitted data to this command.
type bufferedOutput interface {
	bashfs.File
	ReadView() fs.File
}

func newFilesystem(base bashfs.FileSystem) *filesystem {
	return &filesystem{base: base, pending: make(map[string]bufferedOutput)}
}

func (f *filesystem) Err() error { return f.err }

func (f *filesystem) outputError(err error) wasi.Errno {
	if err != nil && f.err == nil {
		f.err = err
	}
	return errno(err)
}

func errno(err error) wasi.Errno {
	switch {
	case errors.Is(err, bashfs.ErrReadOnly):
		return wasi.EROFS
	case errors.Is(err, bashfs.ErrNotDirectory):
		return wasi.ENOTDIR
	case errors.Is(err, bashfs.ErrIsDirectory):
		return wasi.EISDIR
	case errors.Is(err, bashfs.ErrSymlinkLoop):
		return wasi.ELOOP
	}
	return wasi.UnwrapOSError(err)
}

func (f *filesystem) OpenFile(name string, flags wasi.Oflag, perm fs.FileMode) (wasi.File, wasi.Errno) {
	name = bashfs.Resolve("/", name)
	if flags&wasi.O_NOFOLLOW != 0 {
		if info, err := f.base.Lstat(name); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return nil, errno(err)
		} else if err == nil && info.Mode()&fs.ModeSymlink != 0 {
			return nil, wasi.ELOOP
		}
	}
	if flags&wasi.O_DIRECTORY != 0 {
		if info, err := f.base.Stat(name); err != nil {
			return nil, errno(err)
		} else if !info.IsDir() {
			return nil, wasi.ENOTDIR
		}
	}
	if flags&(wasi.O_RDWR|wasi.O_WRONLY|wasi.O_CREAT) == 0 {
		var source fs.FS = f.base
		if out := f.pending[name]; out != nil {
			source = singleFile{out.ReadView()}
		}
		return (&sysfs.AdaptFS{FS: source}).OpenFile(name, flags, perm)
	}
	// fs.FS.Open cannot pass create, truncate or append through AdaptFS.
	handle, err := f.base.OpenFile(name, openFlags(flags), perm)
	if err != nil {
		return nil, errno(err)
	}
	file, code := (&sysfs.AdaptFS{FS: singleFile{handle}}).OpenFile(name, flags, perm)
	if code != 0 {
		_ = handle.Close()
		return nil, code
	}
	if out, ok := handle.(bufferedOutput); ok {
		f.pending[name] = out
	}
	return &outputFile{File: file, fs: f, name: name, handle: handle, appendMode: flags&wasi.O_APPEND != 0}, 0
}

type singleFile struct{ fs.File }

func (f singleFile) Open(string) (fs.File, error) { return f.File, nil }

func openFlags(flags wasi.Oflag) int {
	var out int
	if flags&wasi.O_WRONLY != 0 {
		out |= os.O_WRONLY
	}
	if flags&wasi.O_RDWR != 0 {
		out |= os.O_RDWR
	}
	if flags&wasi.O_CREAT != 0 {
		out |= os.O_CREATE
	}
	if flags&wasi.O_TRUNC != 0 {
		out |= os.O_TRUNC
	}
	if flags&wasi.O_APPEND != 0 {
		out |= os.O_APPEND
	}
	if flags&wasi.O_EXCL != 0 {
		out |= os.O_EXCL
	}
	return out
}

func stat(info fs.FileInfo, err error) (sys.Stat_t, wasi.Errno) {
	if err != nil {
		return sys.Stat_t{}, errno(err)
	}
	return sys.NewStat_t(info), 0
}

func (f *filesystem) Stat(name string) (sys.Stat_t, wasi.Errno) {
	name = bashfs.Resolve("/", name)
	if out := f.pending[name]; out != nil {
		return stat(out.Stat())
	}
	return stat(f.base.Stat(name))
}

func (f *filesystem) Lstat(name string) (sys.Stat_t, wasi.Errno) {
	return stat(f.base.Lstat(bashfs.Resolve("/", name)))
}

func (f *filesystem) Mkdir(name string, perm fs.FileMode) wasi.Errno {
	return errno(f.base.Mkdir(bashfs.Resolve("/", name), perm))
}

func (f *filesystem) Rename(from, to string) wasi.Errno {
	return errno(f.base.Rename(bashfs.Resolve("/", from), bashfs.Resolve("/", to)))
}

func (f *filesystem) Unlink(name string) wasi.Errno {
	return f.remove(name, false)
}

func (f *filesystem) Rmdir(name string) wasi.Errno {
	return f.remove(name, true)
}

func (f *filesystem) remove(name string, directory bool) wasi.Errno {
	name = bashfs.Resolve("/", name)
	if info, err := f.base.Lstat(name); err != nil {
		return errno(err)
	} else if directory && !info.IsDir() {
		return wasi.ENOTDIR
	} else if !directory && info.IsDir() {
		return wasi.EISDIR
	}
	return errno(f.base.Remove(name))
}

// AdaptFS supplies reads, stats and seeks on the open file. Keep writes and
// Close here so the original workspace errors survive WASI errno conversion.
type outputFile struct {
	wasi.File
	fs         *filesystem
	name       string
	handle     bashfs.File
	appendMode bool
}

func (o *outputFile) IsAppend() bool { return o.appendMode }

func (o *outputFile) Write(p []byte) (int, wasi.Errno) {
	n, err := o.handle.Write(p)
	return n, o.fs.outputError(err)
}

func (o *outputFile) Truncate(size int64) wasi.Errno {
	return o.fs.outputError(o.handle.Truncate(size))
}

func (o *outputFile) Close() wasi.Errno {
	delete(o.fs.pending, o.name)
	return o.fs.outputError(o.handle.Close())
}
