package media

import (
	"errors"
	"io"
	"io/fs"
	"testing"

	wasi "github.com/tetratelabs/wazero/experimental/sys"

	bashfs "clara/pkg/go-bash/fs"
	"clara/pkg/go-bash/fs/memfs"
)

func open(t *testing.T, f wasi.FS, name string, flags wasi.Oflag) wasi.File {
	t.Helper()
	file, code := f.OpenFile(name, flags, 0644)
	if code != 0 {
		t.Fatalf("open %q: %v", name, code)
	}
	return file
}

func TestFilesystemSeekableOutput(t *testing.T) {
	base := memfs.New()
	f := newFilesystem(base)
	if err := base.WriteFile("/out.wav", []byte("obsolete data"), 0644); err != nil {
		t.Fatal(err)
	}
	if _, code := f.OpenFile("out.wav", wasi.O_WRONLY|wasi.O_CREAT|wasi.O_EXCL, 0644); code != wasi.EEXIST {
		t.Fatalf("exclusive open: %v", code)
	}
	out := open(t, f, "out.wav", wasi.O_RDWR|wasi.O_TRUNC|wasi.O_CREAT)
	if n, code := out.Write([]byte("0000data")); code != 0 || n != 8 {
		t.Fatalf("write: %d, %v", n, code)
	}
	if pos, code := out.Seek(0, io.SeekStart); code != 0 || pos != 0 {
		t.Fatalf("rewind: %d, %v", pos, code)
	}
	if n, code := out.Write([]byte("RIFF")); code != 0 || n != 4 {
		t.Fatalf("patch header: %d, %v", n, code)
	}
	var buf [4]byte
	if n, code := out.Read(buf[:]); code != 0 || n != 4 || string(buf[:]) != "data" {
		t.Fatalf("read: %q, %d, %v", buf, n, code)
	}
	if out.Truncate(7) != 0 || out.Close() != 0 {
		t.Fatalf("truncate or close: %v", f.Err())
	}
	appendFile := open(t, f, "/out.wav", wasi.O_WRONLY|wasi.O_APPEND)
	if n, code := appendFile.Write([]byte("a")); code != 0 || n != 1 || !appendFile.IsAppend() || appendFile.Close() != 0 {
		t.Fatalf("append: %d, %v", n, code)
	}
	in := open(t, f, "out.wav", wasi.O_RDONLY)
	defer in.Close()
	if st, code := in.Stat(); code != 0 || st.Size != 8 {
		t.Fatalf("size: %d, %v", st.Size, code)
	}
	if n, code := in.Pread(buf[:], 0); code != 0 || n != 4 || string(buf[:]) != "RIFF" {
		t.Fatalf("read header: %q, %d, %v", buf, n, code)
	}
	if data, err := base.ReadFile("/out.wav"); err != nil || string(data) != "RIFFdata" || f.Err() != nil {
		t.Fatalf("output: %q, %v, %v", data, err, f.Err())
	}
}

func TestFilesystemPaths(t *testing.T) {
	base := memfs.New()
	f := newFilesystem(base)
	if st, code := f.Stat("."); code != 0 || !st.Mode.IsDir() {
		t.Fatalf("root: %v, %v", st, code)
	}
	if f.Mkdir("frames", 0755) != 0 || f.Unlink("/frames") != wasi.EISDIR {
		t.Fatal("expected a directory")
	}
	file := open(t, f, "frames/tmp", wasi.O_CREAT|wasi.O_WRONLY)
	if file.Close() != 0 || f.Rename("/frames/tmp", "frames/帧 1.png") != 0 {
		t.Fatal("failed to rename output")
	}
	dir := open(t, f, "frames", wasi.O_DIRECTORY)
	defer dir.Close()
	if entries, code := dir.Readdir(-1); code != 0 || len(entries) != 1 || entries[0].Name != "帧 1.png" {
		t.Fatalf("directory: %v, %v", entries, code)
	}
	if _, code := f.OpenFile("frames/帧 1.png", wasi.O_DIRECTORY, 0); code != wasi.ENOTDIR {
		t.Fatalf("open file as directory: %v", code)
	}
	if f.Rmdir("frames/帧 1.png") != wasi.ENOTDIR || f.Rmdir("frames") == 0 {
		t.Fatal("rmdir accepted a file or a nonempty directory")
	}
	if err := base.Symlink("/frames/帧 1.png", "/link"); err != nil {
		t.Fatal(err)
	}
	if st, code := f.Lstat("link"); code != 0 || st.Mode&fs.ModeSymlink == 0 {
		t.Fatalf("lstat: %v, %v", st, code)
	}
	if st, code := f.Stat("link"); code != 0 || !st.Mode.IsRegular() {
		t.Fatalf("stat: %v, %v", st, code)
	}
	if _, code := f.OpenFile("link", wasi.O_NOFOLLOW, 0); code != wasi.ELOOP {
		t.Fatalf("open symlink: %v", code)
	}
	if f.Unlink("link") != 0 || f.Unlink("frames/帧 1.png") != 0 || f.Unlink("link") != wasi.ENOENT || f.Err() != nil {
		t.Fatalf("unlink: %v", f.Err())
	}
	if code := f.Rmdir("frames"); code != 0 {
		t.Fatalf("rmdir: %v", code)
	}
}

type commitFailureFS struct{ bashfs.FileSystem }

func (f commitFailureFS) OpenFile(name string, flags int, mode fs.FileMode) (bashfs.File, error) {
	file, err := f.FileSystem.OpenFile(name, flags, mode)
	if err != nil {
		return nil, err
	}
	return commitFailureFile{file}, nil
}

type commitFailureFile struct{ bashfs.File }

func (f commitFailureFile) Close() error {
	return errors.Join(f.File.Close(), bashfs.ErrReadOnly)
}

func TestFilesystemOutputErrors(t *testing.T) {
	base := memfs.New()
	if err := base.SetMaxBytes(1); err != nil {
		t.Fatal(err)
	}
	f := newFilesystem(commitFailureFS{base})
	if _, code := f.Stat("missing"); code != wasi.ENOENT || f.Err() != nil {
		t.Fatalf("missing input: %v, %v", code, f.Err())
	}
	file := open(t, f, "out", wasi.O_CREAT|wasi.O_WRONLY)
	if _, code := file.Write([]byte("x")); code != 0 || file.Close() != wasi.EROFS || !errors.Is(f.Err(), bashfs.ErrReadOnly) {
		t.Fatalf("lost close error: %v", f.Err())
	}
	f = newFilesystem(commitFailureFS{base})
	file = open(t, f, "out", wasi.O_WRONLY)
	if _, code := file.Write([]byte("xx")); code == 0 || f.Err() == nil {
		t.Fatal("lost quota error")
	}
	first := f.Err()
	if file.Close() != wasi.EROFS || !errors.Is(f.Err(), first) {
		t.Fatalf("close masked write error: %v", f.Err())
	}
}
