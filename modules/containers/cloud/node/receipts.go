package node

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"

	"github.com/ClarkQAQ/podkit"
	"github.com/ClarkQAQ/podkit/oci"
)

// Persist the binding floor before acknowledging a destructive operation.
// A retry with the same job ID returns the original outcome.
type receipt struct {
	Binding int64
	Job, Op string
}

func (w *Worker) receipt(id string) (receipt, error) {
	var r receipt
	b, err := os.ReadFile(w.home.Path("receipt-" + id))
	if errors.Is(err, fs.ErrNotExist) {
		return r, nil
	}
	if err != nil {
		return r, err
	}
	err = json.Unmarshal(b, &r)
	return r, err
}
func (w *Worker) record(id string, r receipt) error {
	f, err := os.CreateTemp(string(w.home), ".receipt-")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if err = errors.Join(json.NewEncoder(f).Encode(r), f.Sync(), f.Close()); err != nil {
		return err
	}
	return os.Rename(f.Name(), w.home.Path("receipt-"+id))
}
func (i *instance) replaceImage(ctx context.Context, q Request, dir string) error {
	home := i.worker.home
	if !validID(q.Path) || q.Image == nil {
		return fs.ErrInvalid
	}
	view, err := oci.OpenFiles(ctx, q.Image.Digest, oci.Options{Home: home, Platform: q.Image.Platform, PinnedDigest: q.Image.Digest}, podkit.Config{})
	if err != nil {
		return err
	}
	if err = view.Close(); err != nil {
		return err
	}
	old := home.Path("previous-" + q.Path)
	if _, err = os.Stat(old); errors.Is(err, fs.ErrNotExist) {
		if err = os.Rename(dir, old); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	}
	return nil
}
func (w *Worker) restoreOnce(ctx context.Context, file string, q Request) error {
	if !validID(q.ID) || !validID(q.Path) {
		return fs.ErrInvalid
	}
	r, err := w.receipt(q.ID)
	if err != nil {
		return err
	}
	if r.Job == q.Path && r.Op == q.Op {
		return nil
	}
	if r.Binding > q.Binding {
		return errors.New("stale_container_binding")
	}
	if err = verify(file, q.To); err != nil {
		return err
	}
	if err = w.restore(ctx, file, q); err != nil {
		return err
	}
	return w.record(q.ID, receipt{q.Binding, q.Path, q.Op})
}
func publishDir(src, dest, job string) error {
	if !validID(job) {
		return fs.ErrInvalid
	}
	if err := os.MkdirAll(filepath.Dir(dest), 0700); err != nil {
		return err
	}
	marker := ".clara-import"
	if _, err := os.Stat(dest); err == nil {
		b, err := os.ReadFile(filepath.Join(dest, marker))
		if err == nil && string(b) == job {
			return nil
		}
		return fs.ErrExist
	} else if !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if err := os.WriteFile(filepath.Join(src, marker), []byte(job), 0600); err != nil {
		return err
	}
	return os.Rename(src, dest)
}
func (w *Worker) rollback(q Request) error {
	if !validID(q.ID) || !validID(q.Path) {
		return fs.ErrInvalid
	}
	dirs := []string{w.home.Path("containers/" + q.ID)}
	for _, v := range q.Volumes {
		if !validID(v.ID) {
			return fs.ErrInvalid
		}
		dirs = append(dirs, w.home.Path("volumes/"+v.ID))
	}
	for _, dir := range slices.Backward(dirs) {
		b, err := os.ReadFile(filepath.Join(dir, ".clara-import"))
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		if err == nil && string(b) == q.Path {
			if err = os.RemoveAll(dir); err != nil {
				return err
			}
		}
	}
	return os.RemoveAll(w.home.Path("transfer-" + q.Path))
}
