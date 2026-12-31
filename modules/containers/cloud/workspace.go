package container

import (
	"bytes"
	"context"
	"errors"
	"io"
	"io/fs"
	"maps"
	"slices"
	"strings"
	"time"

	"clara/internal/selected/chat/cloud/composer"
	"clara/internal/selected/containers/cloud/node"
	"clara/internal/selected/containers/cloud/spec"
	corefs "clara/pkg/tool/fs"
	"clara/pkg/tool/shell"
	"clara/pkg/tool/terminal"
	"clara/pkg/util/errs"
)

func (s *Service) References(ctx context.Context, owner string) ([]composer.Device, error) {
	st, err := s.ctl.Snapshot(ctx)
	if err != nil {
		return nil, err
	}
	var refs []composer.Device
	for _, id := range slices.Sorted(maps.Keys(st.Containers)) {
		c := st.Containers[id]
		if c.AccountID == owner && c.NodeID != "" && c.Grant != "deleting" {
			_, readErr := owned(&st, owner, id, false)
			_, writeErr := owned(&st, owner, id, true)
			refs = append(refs, composer.Device{Kind: "container", ID: id, Name: c.Name, ReadOnly: writeErr != nil, Unavailable: readErr != nil})
		}
	}
	return refs, nil
}
func owned(st *spec.State, owner, id string, write bool) (*spec.Container, error) {
	return access(st, owner, id, write, false)
}

func access(st *spec.State, owner, id string, write, waitMigration bool) (*spec.Container, error) {
	c := st.Containers[id]
	if c == nil || c.AccountID != owner || c.Grant == "deleting" {
		return nil, fs.ErrNotExist
	}
	if write {
		if c.Grant != "active" || c.ValidUntil > 0 && time.Now().UnixMilli() >= c.ValidUntil {
			return nil, readOnly
		}
		if c.ManualStop {
			return nil, stopped
		}
	}
	if job := pending(st, id); job != nil && (!waitMigration || job.Action != "migrate") {
		return nil, busy
	}
	return c, nil
}
func (s *Service) Writable(ctx context.Context, owner, id string) error {
	st, err := s.ctl.Snapshot(ctx)
	if err != nil {
		return err
	}
	_, err = owned(&st, owner, id, true)
	return err
}
func (s *Service) CrossVolume(ctx context.Context, owner, id, from, to string) (bool, error) {
	st, err := s.ctl.Snapshot(ctx)
	if err != nil {
		return false, err
	}
	if _, err := owned(&st, owner, id, false); err != nil {
		return false, err
	}
	for _, v := range attached(&st, id) {
		on := func(p string) bool { return p == v.Path || strings.HasPrefix(p, v.Path+"/") }
		if on(from) != on(to) {
			return true, nil
		}
	}
	return false, nil
}

type wake struct {
	dispatched bool
	id         string
	waiting    map[*wakeRequest]bool
}

type wakeRequest struct {
	ctx context.Context
	id  string
}

// A wake has a separate identity from the container revision. Placement,
// grants and capacity changes can all advance that revision during a wait.
func (s *Service) joinWake(ctx context.Context, owner, id string) (*wakeRequest, error) {
	lock := s.lock("wake-" + id)
	lock.Lock()
	defer lock.Unlock()
	req := &wakeRequest{ctx: ctx}
	err := s.change(ctx, func(st *spec.State) error {
		c, err := access(st, owner, id, true, true)
		if err != nil {
			return err
		}
		if c.Desired != "running" {
			c.WakeID = randomID()
			c.Desired = "running"
			c.StopReason = ""
			c.Revision++
		}
		req.id = c.WakeID
		return nil
	})
	if err != nil || req.id == "" {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	w := s.waits[id]
	if w == nil || w.id != req.id {
		w = &wake{id: req.id, waiting: map[*wakeRequest]bool{}}
		s.waits[id] = w
	}
	w.waiting[req] = true
	return req, nil
}

func cancelWake(st *spec.State, c *spec.Container) {
	if c.WakeID == "" {
		return
	}
	c.WakeID = ""
	if c.Grant != "active" || c.Policy.AlwaysRunning || c.ManualStop || c.Status == "running" || c.Status == "starting" || c.Desired != "running" {
		return
	}
	if c.Policy.NodeChange != "immediate" && pending(st, c.ID) == nil {
		c.TargetNodeID = ""
	}
	c.Desired = "stopped"
	c.StopReason = "idle"
	c.Revision++
}

func (s *Service) leaveWake(id string, req *wakeRequest) {
	lock := s.lock("wake-" + id)
	lock.Lock()
	defer lock.Unlock()
	s.mu.Lock()
	w := s.waits[id]
	if w == nil || !w.waiting[req] {
		s.mu.Unlock()
		return
	}
	delete(w.waiting, req)
	last := len(w.waiting) == 0
	if last {
		delete(s.waits, id)
	}
	s.mu.Unlock()
	if last && !w.dispatched {
		_ = s.change(context.WithoutCancel(req.ctx), func(st *spec.State) error {
			if c := st.Containers[id]; c != nil && c.WakeID == req.id {
				cancelWake(st, c)
			}
			return nil
		})
	}
}

// The node call immediately following this check owns the dispatch. Once
// claimed, canceling a workspace request must not stop an admitted startup.
func (s *Service) claimWake(ctx context.Context, c *spec.Container) error {
	lock := s.lock("wake-" + c.ID)
	lock.Lock()
	defer lock.Unlock()
	s.mu.Lock()
	group := s.waits[c.ID]
	s.mu.Unlock()
	active := false
	err := s.ctl.Apply(ctx, func(st *spec.State) error {
		current := st.Containers[c.ID]
		if current == nil || current.WakeID != c.WakeID || current.Revision != c.Revision || current.BindingVersion != c.BindingVersion || current.GrantVersion != c.GrantVersion {
			return context.Canceled
		}
		if group != nil && group.id == c.WakeID {
			for req := range group.waiting {
				if req.ctx.Err() == nil {
					active = true
					break
				}
			}
		}
		if !active {
			cancelWake(st, current)
			return nil
		}
		if _, err := owned(st, c.AccountID, c.ID, true); err != nil {
			return err
		}
		current.WakeID = ""
		return nil
	})
	if err != nil {
		return err
	}
	if !active {
		return context.Canceled
	}
	group.dispatched = true
	c.WakeID = ""
	return nil
}

func (s *Service) await(ctx context.Context, owner, id string) error {
	req, err := s.joinWake(ctx, owner, id)
	if err != nil {
		return err
	}
	if req != nil {
		defer s.leaveWake(id, req)
	}
	changes, stop := s.db.WatchContainerChanges()
	defer stop()
	s.signal()
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		st, err := s.ctl.Snapshot(ctx)
		if err != nil {
			return err
		}
		c, err := access(&st, owner, id, true, true)
		if err != nil {
			return err
		}
		if c.Desired != "running" {
			return busy
		}
		if c.Status == "running" && c.Wait == "" && pending(&st, id) == nil {
			return ctx.Err()
		}
		if c.Status == "error" && c.Error != "" {
			return errors.New(c.Error)
		}
		if c.Wait == "node" || c.Wait == "image" {
			return offline
		}
		var expires <-chan time.Time
		if c.ValidUntil > 0 {
			expires = time.After(time.Until(time.UnixMilli(c.ValidUntil)))
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-changes:
		case <-expires:
		}
	}
}

func (s *Service) call(ctx context.Context, owner, id string, write bool, q node.Request, body io.Reader) (node.Reply, error) {
	// Reconcile a reconnected node before deciding whether a fresh wake is
	// needed. Only these preflight steps may repeat, never the caller's I/O.
	var waited, synchronized bool
	for {
		st, err := s.ctl.Snapshot(ctx)
		if err != nil {
			return node.Reply{}, err
		}
		c, err := access(&st, owner, id, write, write && !waited)
		if err != nil {
			return node.Reply{}, err
		}
		migrating := pending(&st, id) != nil
		ready := c.Status == "running" && c.Desired == "running" && c.Wait == "" && !migrating
		if write && !ready {
			if waited {
				return node.Reply{}, busy
			}
			if err = s.await(ctx, owner, id); err != nil {
				return node.Reply{}, err
			}
			waited = true
			synchronized = false
			continue
		}
		client := s.client(c.NodeID)
		if client == nil {
			return node.Reply{}, offline
		}
		if !s.synced(&st, c) || c.Status == "pending" || c.Status == "" {
			if synchronized {
				return node.Reply{}, busy
			}
			lock := s.lock(id)
			lock.Lock()
			if !s.synced(&st, c) || c.Status == "pending" || c.Status == "" {
				err = s.sync(ctx, id)
			}
			lock.Unlock()
			if err != nil {
				return node.Reply{}, err
			}
			synchronized = true
			continue
		}
		q.ID, q.Binding, q.Revision = id, c.BindingVersion, c.Revision
		if err := ctx.Err(); err != nil {
			return node.Reply{}, err
		}
		if q.Op == "read" || q.Op == "write" {
			return s.transfer(ctx, client, q, body)
		}
		return client.Call(ctx, q, body)
	}
}
func (s *Service) Command(ctx context.Context, owner, id string, cmd shell.Spec) (shell.CommandResult, error) {
	out, err := s.call(ctx, owner, id, true, node.Request{Op: "shell", Shell: &cmd}, nil)
	if out.Shell == nil {
		return shell.CommandResult{}, err
	}
	return *out.Shell, err
}
func (s *Service) Terminal(ctx context.Context, owner, id string, r terminal.Request) (terminal.Frame, error) {
	out, err := s.call(ctx, owner, id, r.Op == "open" || r.Op == "send" || r.Op == "write", node.Request{Op: "terminal", Terminal: &r}, nil)
	if out.Terminal == nil {
		if (r.Op == "close" || r.Op == "detach") && errors.Is(err, fs.ErrNotExist) {
			err = nil
		}
		return terminal.Frame{}, err
	}
	return *out.Terminal, err
}

type files struct {
	service   *Service
	owner, id string
}

func (s *Service) Files(ctx context.Context, owner, id string) (corefs.FS, func() error, error) {
	st, err := s.ctl.Snapshot(ctx)
	if err != nil {
		return nil, nil, err
	}
	if _, err = owned(&st, owner, id, false); err != nil {
		return nil, nil, err
	}
	return files{s, owner, id}, func() error { return nil }, nil
}
func (f files) do(ctx context.Context, q node.Request, body io.Reader) (node.Reply, error) {
	write := q.Op != "read" && q.Op != "stat" && q.Op != "list"
	out, err := f.service.call(ctx, f.owner, f.id, write, q, body)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		err = errs.Wrap(errs.CodeNotFound, "path not found", err)
	case errors.Is(err, fs.ErrExist):
		err = errs.Wrap(errs.CodeConflict, "path already exists", err)
	}
	return out, err
}
func (f files) Stat(ctx context.Context, p corefs.Path) (corefs.Entry, error) {
	out, err := f.do(ctx, node.Request{Op: "stat", Path: p.String()}, nil)
	return out.Entry, err
}
func (f files) ReadDir(ctx context.Context, p corefs.Path) ([]corefs.Entry, error) {
	out, err := f.do(ctx, node.Request{Op: "list", Path: p.String()}, nil)
	return out.Entries, err
}
func (f files) Open(ctx context.Context, p corefs.Path) (io.ReadCloser, error) {
	out, err := f.do(ctx, node.Request{Op: "read", Path: p.String()}, nil)
	return out.Body, err
}
func (f files) ReadAt(ctx context.Context, p corefs.Path, off, n int64) ([]byte, error) {
	if n == 0 {
		return nil, nil
	}
	out, err := f.do(ctx, node.Request{Op: "read", Path: p.String(), Offset: off, Length: n}, nil)
	if err != nil {
		return nil, err
	}
	defer out.Body.Close()
	return io.ReadAll(out.Body)
}
func (f files) ReadFile(ctx context.Context, p corefs.Path, n int64) ([]byte, error) {
	if n > 0 {
		return f.ReadAt(ctx, p, 0, n)
	}
	r, err := f.Open(ctx, p)
	if err != nil {
		return nil, err
	}
	defer r.Close()
	return io.ReadAll(r)
}
func (f files) WriteFile(ctx context.Context, p corefs.Path, data []byte, o corefs.WriteOptions) (corefs.Entry, error) {
	return f.WriteStream(ctx, p, bytes.NewReader(data), o)
}
func (f files) WriteStream(ctx context.Context, p corefs.Path, r io.Reader, o corefs.WriteOptions) (corefs.Entry, error) {
	out, err := f.do(ctx, node.Request{Op: "write", Path: p.String(), Mode: o.Mode, Parents: o.CreateDirs, Overwrite: o.Overwrite}, r)
	return out.Entry, err
}
func (f files) Mkdir(ctx context.Context, p corefs.Path, mode fs.FileMode) error {
	_, err := f.do(ctx, node.Request{Op: "mkdir", Path: p.String(), Mode: mode}, nil)
	return err
}
func (f files) MkdirAll(ctx context.Context, p corefs.Path, mode fs.FileMode) error {
	_, err := f.do(ctx, node.Request{Op: "mkdir", Path: p.String(), Mode: mode, Parents: true}, nil)
	return err
}
func (f files) Remove(ctx context.Context, p corefs.Path, o corefs.RemoveOptions) error {
	_, err := f.do(ctx, node.Request{Op: "remove", Path: p.String(), Recursive: o.Recursive}, nil)
	return err
}
func (f files) RemoveVerified(ctx context.Context, p corefs.Path, r corefs.Removal) error {
	_, err := f.do(ctx, node.Request{Op: "verify", Path: p.String(), Manifest: map[string]corefs.Removal{p.String(): r}}, nil)
	return err
}
func (f files) Rename(ctx context.Context, a, b corefs.Path) error {
	return f.RenameNoReplace(ctx, a, b)
}
func (f files) RenameNoReplace(ctx context.Context, a, b corefs.Path) error {
	_, err := f.do(ctx, node.Request{Op: "rename", Path: a.String(), To: b.String()}, nil)
	return err
}
func (f files) RenameReplacing(ctx context.Context, a, b corefs.Path) error {
	_, err := f.do(ctx, node.Request{Op: "rename", Path: a.String(), To: b.String(), Overwrite: true}, nil)
	return err
}

func (f files) RetireTree(ctx context.Context, path string, manifest map[string]corefs.Removal) error {
	_, err := f.do(ctx, node.Request{Op: "verify", Path: path, Manifest: manifest}, nil)
	return err
}
