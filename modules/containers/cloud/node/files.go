package node

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"io"
	"io/fs"
	"os"
	"path"
	"time"

	corefs "clara/pkg/tool/fs"
	"github.com/ClarkQAQ/podkit"
	"github.com/ClarkQAQ/podkit/oci"
)

func (i *instance) authorize(q Request, write bool) error {
	if q.Binding != i.c.BindingVersion || q.Revision != i.c.Revision {
		return errors.New("stale_container_revision")
	}
	if i.c.Grant == "deleting" || write && (i.vm == nil || i.c.ManualStop || i.expired(time.Now())) {
		return fs.ErrPermission
	}
	return nil
}
func (i *instance) begin(ctx context.Context, q Request, write bool) (*podkit.Files, func(), error) {
	i.mu.Lock()
	defer i.mu.Unlock()
	if err := i.authorize(q, write); err != nil {
		return nil, nil, err
	}
	if i.vm != nil {
		i.busy++
		return i.vm.Files, i.finish, nil
	}
	opts, cfg := i.config()
	ref := ""
	if _, err := os.Stat(opts.Home.Path("containers/" + opts.Name + "/image.json")); errors.Is(err, fs.ErrNotExist) {
		opts.Name = ""
		ref = i.image.Digest
	}
	view, err := oci.OpenFiles(ctx, ref, opts, cfg)
	if err != nil {
		return nil, nil, err
	}
	i.views++
	return view.Files, func() { view.Close(); i.mu.Lock(); i.views--; i.mu.Unlock() }, nil
}
func (i *instance) finish() { i.mu.Lock(); i.busy--; i.lastIdle = time.Now(); i.mu.Unlock() }

type fileStream struct {
	io.Reader
	close func() error
}

func (f *fileStream) Close() error {
	if f.close == nil {
		return nil
	}
	fn := f.close
	f.close = nil
	return fn()
}
func entry(name string, info fs.FileInfo) corefs.Entry {
	return corefs.Entry{Path: corefs.Path(name), Name: path.Base(name), Mode: info.Mode(), Size: info.Size(), IsDir: info.IsDir(), IsLink: info.Mode()&fs.ModeSymlink != 0, ModTime: info.ModTime()}
}
func (i *instance) files(ctx context.Context, q Request, src io.Reader) (out Reply, err error) {
	write := q.Op != "stat" && q.Op != "list" && q.Op != "read"
	d, done, err := i.begin(ctx, q, write)
	if err != nil {
		return out, err
	}
	defer func() {
		if out.Body == nil {
			done()
		}
	}()
	name := q.Path
	if !path.IsAbs(name) || path.Clean(name) != name {
		return out, fs.ErrInvalid
	}
	if write && name == "/" && q.Op != "mkdir" {
		return out, fs.ErrPermission
	}
	switch q.Op {
	case "list":
		entries, err := d.ReadDir(ctx, name)
		if err != nil {
			return out, err
		}
		for _, e := range entries {
			info, err := e.Info()
			if err != nil {
				return out, err
			}
			out.Entries = append(out.Entries, entry(path.Join(name, e.Name()), info))
		}
		return out, nil
	case "read":
		if q.Offset < 0 || q.Length < 0 {
			return out, fs.ErrInvalid
		}
		f, err := d.Open(ctx, name)
		if err != nil {
			return out, err
		}
		var reader io.Reader = f
		if q.Length > 0 {
			reader = io.NewSectionReader(f, q.Offset, q.Length)
		}
		out.Body = &fileStream{reader, func() error { defer done(); return f.Close() }}
		return out, nil
	case "write":
		if q.Parents {
			if err := d.MkdirAll(ctx, path.Dir(name), 0755); err != nil {
				return out, err
			}
		}
		stage := path.Join(path.Dir(name), ".clara-write-"+rand.Text())
		if q.Mode == 0 {
			q.Mode = 0644
		}
		f, err := d.OpenFile(ctx, stage, os.O_CREATE|os.O_EXCL|os.O_WRONLY, q.Mode)
		if err != nil {
			return out, err
		}
		defer d.Remove(context.WithoutCancel(ctx), stage)
		_, err = io.Copy(f, src)
		if err = errors.Join(err, f.Close()); err != nil {
			return out, err
		}
		if err = d.Replace(ctx, stage, name, q.Overwrite); err != nil {
			return out, err
		}
	case "stat":
	case "mkdir":
		if q.Parents {
			return out, d.MkdirAll(ctx, name, q.Mode)
		}
		return out, d.Mkdir(ctx, name, q.Mode)
	case "remove":
		if q.Recursive {
			return out, d.RemoveAll(ctx, name)
		}
		return out, d.Remove(ctx, name)
	case "verify":
		return out, d.Exclusive(ctx, func(locked *podkit.Files) error {
			if err := verifyTree(ctx, locked, name, q.Manifest); err != nil {
				return err
			}
			return locked.RemoveAll(ctx, name)
		})
	case "rename":
		if !path.IsAbs(q.To) || path.Clean(q.To) != q.To || q.To == "/" {
			return out, fs.ErrInvalid
		}
		return out, d.Replace(ctx, name, q.To, q.Overwrite)
	default:
		return out, fs.ErrInvalid
	}
	info, err := d.Lstat(ctx, name)
	if err != nil {
		return out, err
	}
	out.Entry = entry(name, info)
	return out, nil
}

func verifyTree(ctx context.Context, d *podkit.Files, root string, manifest map[string]corefs.Removal) error {
	conflict := errors.New("move_source_changed")
	if err := d.CheckMoveSource(ctx, root); err != nil {
		return errors.Join(conflict, err)
	}
	todo := []string{root}
	seen := 0
	for len(todo) > 0 {
		name := todo[len(todo)-1]
		todo = todo[:len(todo)-1]
		expected, ok := manifest[name]
		if !ok {
			return conflict
		}
		st, err := d.Lstat(ctx, name)
		if err != nil {
			return err
		}
		if !expected.MatchesInfo(st) || !st.ModTime().Equal(expected.ModTime) || expected.Size != st.Size() {
			return conflict
		}
		seen++
		if st.IsDir() {
			entries, err := d.ReadDir(ctx, name)
			if err != nil {
				return err
			}
			for _, e := range entries {
				todo = append(todo, path.Join(name, e.Name()))
			}
			continue
		}
		file, err := d.Open(ctx, name)
		if err != nil {
			return err
		}
		hash := sha256.New()
		_, err = io.Copy(hash, file)
		if err = errors.Join(err, file.Close()); err != nil {
			return err
		}
		if !bytes.Equal(hash.Sum(nil), expected.Digest[:]) {
			return conflict
		}
	}
	if seen != len(manifest) {
		return conflict
	}
	return ctx.Err()
}
