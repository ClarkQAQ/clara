package agentfs

import (
	"bytes"
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"path"
	"strings"
	"sync"
	"time"

	"clara/internal/blob"
	bashfs "clara/pkg/go-bash/fs"
)

type BashFS struct {
	Namespace
	Context  context.Context
	versions *sync.Map
}

var _ bashfs.FileSystem = BashFS{}

type info struct{ blob.Entry }

func (i info) Name() string       { return path.Base(i.Path) }
func (i info) Size() int64        { return i.Entry.Size }
func (i info) Mode() fs.FileMode  { return i.Entry.Mode }
func (i info) ModTime() time.Time { return i.Modified }
func (i info) IsDir() bool        { return i.Mode().IsDir() }
func (i info) Sys() any           { return nil }

func absolute(name string) string {
	if !strings.HasPrefix(name, "/") {
		return "/" + name
	}
	return name
}

func (f BashFS) Stat(name string) (fs.FileInfo, error) {
	entry, err := f.Namespace.Stat(f.Context, absolute(name))
	if err != nil {
		return nil, err
	}
	entry.Modified = inTimezone(f.Context, entry.Modified)
	return info{entry}, nil
}

func (f BashFS) ReadDir(name string) ([]fs.DirEntry, error) {
	entries, err := f.Namespace.List(f.Context, absolute(name))
	if err != nil {
		return nil, err
	}
	result := make([]fs.DirEntry, 0, len(entries))
	for _, entry := range entries {
		entry.Modified = inTimezone(f.Context, entry.Modified)
		result = append(result, fs.FileInfoToDirEntry(info{entry}))
	}
	return result, nil
}

func (f BashFS) ReadFile(name string) ([]byte, error) {
	name, err := blob.Clean(absolute(name))
	if err != nil {
		return nil, err
	}
	data, _, err := f.readFile(name)
	return data, err
}

func (f BashFS) readFile(name string) ([]byte, string, error) {
	data, revision, err := f.Namespace.readVersion(f.Context, name)
	if err == nil && f.versions != nil && revision != "" {
		f.versions.Store(name, revision)
	}
	return data, revision, err
}

func (f BashFS) WriteFile(name string, body []byte, mode os.FileMode) error {
	name, err := blob.Clean(absolute(name))
	if err != nil {
		return err
	}
	return f.writeVersion(name, body, mode, true, f.readRevision(name))
}

// Commands such as sed -i read and write through separate calls. Retain just
// the digest for this script so a concurrent editor can invalidate the write.
func (f BashFS) readRevision(name string) string {
	if f.versions != nil {
		if revision, ok := f.versions.Load(name); ok {
			return revision.(string)
		}
	}
	return ""
}

func (f BashFS) writeVersion(name string, body []byte, mode os.FileMode, overwrite bool, revision string) error {
	err := f.Namespace.write(f.Context, name, body, mode, false, overwrite, revision)
	if err == nil && f.versions != nil {
		f.versions.Delete(name)
	}
	return err
}

func (f BashFS) AppendFile(name string, body []byte, mode os.FileMode) error {
	file, err := f.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_APPEND, mode)
	if err != nil {
		return err
	}
	_, err = file.Write(body)
	return errors.Join(err, file.Close())
}

func (f BashFS) Open(name string) (fs.File, error) { return f.OpenFile(name, os.O_RDONLY, 0) }

func (f BashFS) OpenFile(name string, flags int, mode os.FileMode) (bashfs.File, error) {
	name, err := blob.Clean(absolute(name))
	if err != nil {
		return nil, err
	}
	stat, err := f.Stat(name)
	missing := errors.Is(err, fs.ErrNotExist)
	if err != nil && (!missing || flags&os.O_CREATE == 0) {
		return nil, err
	}
	if !missing && flags&os.O_CREATE != 0 && flags&os.O_EXCL != 0 {
		return nil, fs.ErrExist
	}
	writable := flags&(os.O_WRONLY|os.O_RDWR) != 0
	file := &handle{fs: f, name: name, stat: stat, mode: mode, writable: writable,
		readable: flags&os.O_WRONLY == 0, append: flags&os.O_APPEND != 0, created: missing}
	switch {
	case missing:
		err = nil
		file.dirty = true
		file.stat = info{blob.Entry{Path: name, Mode: mode, Modified: inTimezone(f.Context, time.Now())}}
	case stat.IsDir():
		if writable {
			return nil, bashfs.ErrIsDirectory
		}
	case flags&os.O_TRUNC != 0 && writable:
		file.dirty = true
		file.mode = stat.Mode()
		file.revision = f.readRevision(name)
		if file.revision == "" {
			file.revision, err = f.Namespace.revision(f.Context, name)
		}
	default:
		file.mode = stat.Mode()
		file.data, file.revision, err = f.readFile(name)
	}
	if err != nil {
		return nil, err
	}
	return file, nil
}

type handle struct {
	fs                                                 BashFS
	name                                               string
	revision                                           string
	stat                                               fs.FileInfo
	mode                                               fs.FileMode
	data                                               []byte
	offset                                             int64
	dirOffset                                          int
	writable, readable, append, created, dirty, closed bool
}

var _ fs.ReadDirFile = (*handle)(nil)

// ReadView gives a single-threaded muxer an independent cursor over the
// bytes it has written so far, before Close commits the workspace revision.
func (h *handle) ReadView() fs.File {
	return &handle{fs: h.fs, name: h.name, stat: h.stat, mode: h.mode, data: h.data, readable: true}
}

func (h *handle) Stat() (fs.FileInfo, error) {
	if h.closed {
		return nil, fs.ErrClosed
	}
	if h.stat.IsDir() {
		return h.stat, nil
	}
	return info{blob.Entry{Path: h.name, Mode: h.mode, Size: int64(len(h.data)), Modified: h.stat.ModTime()}}, nil
}

func (h *handle) Read(p []byte) (int, error) {
	if h.closed || !h.readable {
		return 0, fs.ErrPermission
	}
	if h.stat.IsDir() {
		return 0, bashfs.ErrIsDirectory
	}
	if h.offset >= int64(len(h.data)) {
		return 0, io.EOF
	}
	n := copy(p, h.data[h.offset:])
	h.offset += int64(n)
	return n, nil
}

func (h *handle) ReadDir(n int) ([]fs.DirEntry, error) {
	if h.closed || !h.stat.IsDir() {
		return nil, fs.ErrInvalid
	}
	entries, err := h.fs.ReadDir(h.name)
	if err != nil {
		return nil, err
	}
	if h.dirOffset >= len(entries) {
		if n > 0 {
			return nil, io.EOF
		}
		return nil, nil
	}
	end := len(entries)
	if n > 0 {
		end = min(end, h.dirOffset+n)
	}
	batch := entries[h.dirOffset:end]
	h.dirOffset = end
	return batch, nil
}

func (h *handle) Write(p []byte) (int, error) {
	if h.closed || !h.writable {
		return 0, fs.ErrPermission
	}
	if h.append {
		h.offset = int64(len(h.data))
	}
	if int64(len(p)) > h.fs.Store.MaxUploadBytes()-h.offset {
		return 0, fs.ErrInvalid
	}
	end := h.offset + int64(len(p))
	if end > int64(len(h.data)) {
		h.data = append(h.data, make([]byte, end-int64(len(h.data)))...)
	}
	copy(h.data[h.offset:end], p)
	h.offset, h.dirty = end, true
	return len(p), nil
}

func (h *handle) Seek(offset int64, whence int) (int64, error) {
	if h.closed || h.stat.IsDir() {
		return 0, fs.ErrInvalid
	}
	reader := bytes.NewReader(h.data)
	_, _ = reader.Seek(h.offset, io.SeekStart)
	next, err := reader.Seek(offset, whence)
	if err != nil || next > h.fs.Store.MaxUploadBytes() {
		return 0, fs.ErrInvalid
	}
	h.offset = next
	return next, nil
}

func (h *handle) Truncate(size int64) error {
	if h.closed || !h.writable || size < 0 || size > h.fs.Store.MaxUploadBytes() {
		return fs.ErrInvalid
	}
	if size < int64(len(h.data)) {
		h.data = h.data[:size]
	} else {
		h.data = append(h.data, make([]byte, size-int64(len(h.data)))...)
	}
	h.dirty = true
	return nil
}

func (h *handle) Close() error {
	if h.closed {
		return fs.ErrClosed
	}
	h.closed = true
	if h.dirty {
		return h.fs.writeVersion(h.name, h.data, h.mode, !h.created, h.revision)
	}
	return nil
}

func (f BashFS) Create(name string) (bashfs.File, error) {
	return f.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0666)
}
func (f BashFS) Mkdir(name string, mode os.FileMode) error {
	return f.Namespace.Mkdir(f.Context, absolute(name), mode, false)
}
func (f BashFS) MkdirAll(name string, mode os.FileMode) error {
	return f.Namespace.Mkdir(f.Context, absolute(name), mode, true)
}
func (f BashFS) Remove(name string) error {
	return f.remove(name, false)
}
func (f BashFS) RemoveAll(name string) error {
	err := f.remove(name, true)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	return err
}
func (f BashFS) remove(name string, recursive bool) error {
	err := f.Namespace.Remove(f.Context, absolute(name), recursive)
	if err == nil && f.versions != nil {
		f.versions.Delete(path.Clean(absolute(name)))
	}
	return err
}
func (f BashFS) Rename(from, to string) error {
	return f.Namespace.Rename(f.Context, absolute(from), absolute(to))
}
func (f BashFS) Lstat(name string) (os.FileInfo, error) { return f.Stat(name) }
func (f BashFS) Realpath(name string) (string, error) {
	name, err := blob.Clean(absolute(name))
	if err != nil {
		return "", err
	}
	_, err = f.Stat(name)
	return name, err
}
func (f BashFS) Chmod(name string, mode os.FileMode) error {
	return f.Namespace.SetMetadata(f.Context, absolute(name), &mode, nil)
}
func (f BashFS) Chtimes(name string, _, modified time.Time) error {
	return f.Namespace.SetMetadata(f.Context, absolute(name), nil, &modified)
}
func (BashFS) Symlink(string, string) error    { return bashfs.ErrNotImplemented }
func (BashFS) Link(string, string) error       { return bashfs.ErrNotImplemented }
func (BashFS) Readlink(string) (string, error) { return "", fs.ErrInvalid }
func (BashFS) AllPaths() []string              { return nil }
