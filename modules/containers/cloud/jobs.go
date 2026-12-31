package container

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"time"

	"clara/internal/selected/containers/cloud/node"
	"clara/internal/selected/containers/cloud/spec"
	corefs "clara/pkg/tool/fs"
)

var errMigrationCancelled = errors.New("container_migration_cancelled")

func pending(st *spec.State, id string) *spec.Job {
	for _, j := range st.Jobs {
		if j.Target == id && j.State != "done" && j.State != "failed" && j.Phase != "cleanup" && j.Phase != "rollback" {
			return j
		}
	}
	return nil
}
func newJob(st *spec.State, op string, c *spec.Container, image string) *spec.Job {
	j := &spec.Job{ID: randomID(), NodeID: c.NodeID, Destination: c.TargetNodeID, Target: c.ID, Binding: c.BindingVersion, ImageID: image, Action: op, CreatedAt: time.Now().UnixMilli(), State: "pending", ArtifactID: randomID()}
	if op == "migrate" {
		j.SourceDiskMiB = max(c.Applied.DiskMiB, (c.Usage.DiskBytes+(1<<20)-1)>>20)
	}
	for _, v := range attached(st, c.ID) {
		if op == "migrate" {
			j.SourceDiskMiB += v.SizeMiB
		}
		j.VolumeIDs = append(j.VolumeIDs, v.ID)
	}
	st.Jobs[j.ID] = j
	return j
}
func (s *Service) jobState(ctx context.Context, j *spec.Job, phase string) error {
	j.Phase = phase
	return s.ctl.Apply(ctx, func(st *spec.State) error {
		current := st.Jobs[j.ID]
		if current == nil || current.State == "done" {
			return busy
		}
		*current = *j
		return nil
	})
}
func (s *Service) process(ctx context.Context, id string) {
	st, err := s.ctl.Snapshot(ctx)
	if err != nil {
		return
	}
	j := st.Jobs[id]
	if j == nil || j.State == "done" || j.State == "failed" {
		return
	}
	lock := s.lock(j.Target)
	lock.Lock()
	defer lock.Unlock()
	j.State = "running"
	j.Error = ""
	if s.jobState(ctx, j, j.Phase) != nil {
		return
	}
	err = s.perform(ctx, j)
	if ctx.Err() != nil {
		return
	}
	_ = s.change(ctx, func(st *spec.State) error {
		current := st.Jobs[id]
		if current == nil {
			return nil
		}
		if err == nil {
			current.State = "done"
			current.Phase = ""
			current.Error = ""
			return nil
		}
		current.Error = err.Error()
		if errors.Is(err, offline) || errors.Is(err, corefs.ErrOutcomeUnknown) || current.Phase == "cleanup" || errors.Is(err, busy) || err.Error() == "container_busy" {
			current.State = "waiting"
			return nil
		}
		current.State = "failed"
		c := st.Containers[j.Target]
		if c != nil && c.BindingVersion == j.Binding && (j.Action != "migrate" || c.TargetNodeID == j.Destination) {
			c.Error = err.Error()
			c.Revision++
			if j.Action == "migrate" {
				c.TargetNodeID = ""
				c.Wait = ""
			}
			if j.Action == "import" {
				delete(st.Containers, c.ID)
				for _, v := range j.VolumeIDs {
					delete(st.Volumes, v)
				}
			}
		}
		return nil
	})
	if err == nil || errors.Is(err, errMigrationCancelled) {
		if j.Action == "migrate" {
			_ = s.removeObject(ctx, j.ArtifactID, false)
		}
		s.signal()
	}
}
func (s *Service) perform(ctx context.Context, j *spec.Job) error {
	st, err := s.ctl.Snapshot(ctx)
	if err != nil {
		return err
	}
	c := st.Containers[j.Target]
	src := s.client(j.NodeID)
	if j.Phase == "rollback" {
		return s.rollbackMigration(ctx, j)
	}
	if j.Phase == "cleanup" {
		if src == nil {
			return offline
		}
		if c != nil && c.NodeID == j.NodeID {
			return errors.New("container_source_rebound")
		}
		return purge(ctx, src, j)
	}
	if c == nil || c.BindingVersion != j.Binding || c.NodeID != j.NodeID {
		return errors.New("container_binding_changed")
	}
	if j.Action == "migrate" && !canSwitch(c, j) {
		return s.rollbackMigration(ctx, j)
	}
	if src == nil {
		return offline
	}
	if j.Action == "delete" {
		if c.Grant != "deleting" {
			return fs.ErrPermission
		}
		q := request(c, "purge")
		q.Path = j.ID
		for _, v := range attached(&st, c.ID) {
			if !v.Retain {
				q.Volumes = append(q.Volumes, v)
			}
		}
		if _, err = src.Call(ctx, q, nil); err != nil {
			return err
		}
		return s.change(ctx, func(st *spec.State) error {
			current := st.Containers[c.ID]
			if current == nil || current.Grant != "deleting" || current.BindingVersion != j.Binding {
				return fs.ErrPermission
			}
			for _, v := range st.Volumes {
				if v.ContainerID == c.ID {
					if v.Retain {
						v.ContainerID = ""
						v.Path = ""
					} else {
						delete(st.Volumes, v.ID)
					}
				}
			}
			delete(st.Containers, c.ID)
			st.Jobs[j.ID].State = "done"
			return nil
		})
	}
	img := st.Images[c.ImageID]
	if img == nil {
		return fs.ErrNotExist
	}
	if j.Action != "import" && j.Phase == "" {
		if err = s.distribute(ctx, c.NodeID, img); err != nil {
			return err
		}
		paused := *c
		paused.Desired = "stopped"
		paused.StopReason = "maintenance"
		paused.RestartAt = ""
		q := request(c, "sync")
		q.Instance = &paused
		q.Image = img
		q.Node = st.Nodes[c.NodeID]
		q.Volumes = attached(&st, c.ID)
		if _, err = src.Call(ctx, q, nil); err != nil {
			return err
		}
		if err = s.export(ctx, j, c, src); err != nil {
			return err
		}
		if err = s.jobState(ctx, j, "saved"); err != nil {
			return err
		}
	}
	if j.Action == "reimage" {
		img = st.Images[j.ImageID]
		if img == nil {
			return fs.ErrNotExist
		}
		if err = s.distribute(ctx, j.NodeID, img); err != nil {
			return err
		}
		if j.Phase != "switching" {
			if err = s.ctl.Apply(ctx, func(st *spec.State) error {
				current := st.Containers[c.ID]
				if current == nil || current.BindingVersion != j.Binding || current.Grant != "active" || current.ValidUntil > 0 && time.Now().UnixMilli() >= current.ValidUntil {
					return fs.ErrPermission
				}
				st.Jobs[j.ID].Phase = "switching"
				return nil
			}); err != nil {
				return err
			}
			j.Phase = "switching"
		}
		q := request(c, "reimage")
		q.Image = img
		q.Path = j.ID
		if _, err = src.Call(ctx, q, nil); err != nil {
			return err
		}
	}
	if j.Action == "migrate" || j.Action == "import" {
		dst := s.client(j.Destination)
		if dst == nil {
			return offline
		}
		if err = s.restore(ctx, j, img, dst); err != nil {
			if errors.Is(err, errMigrationCancelled) {
				return s.rollbackMigration(ctx, j)
			}
			return err
		}
	}
	err = s.change(ctx, func(st *spec.State) error {
		current := st.Containers[j.Target]
		if current == nil || current.BindingVersion != j.Binding || current.NodeID != j.NodeID {
			return errors.New("container_binding_changed")
		}
		st.Jobs[j.ID].Bytes = j.Bytes
		st.Jobs[j.ID].Total = j.Total
		current.Status = "pending"
		current.RunID = ""
		current.Revision++
		current.RestartAt = ""
		current.Error = ""
		if j.Action == "migrate" {
			if !canSwitch(current, j) {
				return errMigrationCancelled
			}
			current.NodeID = j.Destination
			current.Allocation = spec.Hold{NodeID: j.Destination, CPUs: current.Policy.CPUs, MemoryMiB: current.Policy.MemoryMiB, DiskMiB: current.Policy.DiskMiB, ImageID: current.ImageID}
			current.TargetNodeID = ""
			current.Wait = ""
			current.BindingVersion++
			if current.Policy.NodeID != "" {
				current.Policy.NodeID = current.NodeID
			}
			for _, id := range j.VolumeIDs {
				st.Volumes[id].NodeID = current.NodeID
			}
			st.Jobs[j.ID].Phase = "cleanup"
		} else {
			if j.Action == "reimage" {
				current.ImageID = j.ImageID
				if current.Source == "manual" {
					current.Policy.ImageID = j.ImageID
				}
				current.BindingVersion++
				current.Usage = spec.Usage{}
			}
			st.Jobs[j.ID].State = "done"
		}
		return nil
	})
	if err != nil {
		if errors.Is(err, errMigrationCancelled) {
			return s.rollbackMigration(ctx, j)
		}
		// Installation already completed. Recover the transaction using its
		// durable job and node receipt, never fail it into a second binding.
		return errors.Join(corefs.ErrOutcomeUnknown, err)
	}
	if j.Action == "reimage" {
		_, _ = src.Call(ctx, node.Request{Op: "discard", Path: j.ID}, nil)
	}
	if j.Action == "migrate" {
		if err = purge(ctx, src, j); err != nil {
			return err
		}
	}
	return nil
}
func canSwitch(c *spec.Container, j *spec.Job) bool {
	return c.TargetNodeID == j.Destination && c.Grant == "active" && (c.ValidUntil == 0 || c.ValidUntil > time.Now().UnixMilli())
}

// A lost restore acknowledgment may leave a complete copy on the receiver.
// Only remove directories marked by this job and leave the source readable.
func (s *Service) rollbackMigration(ctx context.Context, j *spec.Job) error {
	if j.Phase != "receiving" && j.Phase != "rollback" {
		os.Remove(filepath.Join(s.dir, "export-"+j.ID))
		if src := s.client(j.NodeID); src != nil {
			_, _ = src.Call(ctx, node.Request{Op: "discard", Path: j.ID}, nil)
		}
		return errMigrationCancelled
	}
	if j.Phase != "rollback" {
		if err := s.jobState(ctx, j, "rollback"); err != nil {
			return errors.Join(corefs.ErrOutcomeUnknown, err)
		}
	}
	dst := s.client(j.Destination)
	if dst == nil {
		return offline
	}
	q := node.Request{Op: "rollback", ID: j.Target, Path: j.ID}
	for _, id := range j.VolumeIDs {
		q.Volumes = append(q.Volumes, spec.Volume{ID: id})
	}
	if _, err := dst.Call(ctx, q, nil); err != nil {
		return errors.Join(corefs.ErrOutcomeUnknown, err)
	}
	return errMigrationCancelled
}

func purge(ctx context.Context, src node.Client, j *spec.Job) error {
	q := node.Request{ID: j.Target, Op: "purge", Path: j.ID, Binding: j.Binding, Revision: 1<<63 - 1}
	for _, id := range j.VolumeIDs {
		q.Volumes = append(q.Volumes, spec.Volume{ID: id})
	}
	_, err := src.Call(ctx, q, nil)
	return err
}
func (s *Service) export(ctx context.Context, j *spec.Job, c *spec.Container, src node.Client) error {
	file := filepath.Join(s.dir, "export-"+j.ID)
	f, err := os.OpenFile(file, os.O_RDWR|os.O_CREATE, 0600)
	if err != nil {
		return err
	}
	defer f.Close()
	offset, err := f.Seek(0, io.SeekEnd)
	if err != nil {
		return err
	}
	q := request(c, "export")
	q.Path = j.ID
	q.Offset = offset
	out, err := s.transfer(ctx, src, q, nil)
	if err != nil {
		return err
	}
	defer out.Body.Close()
	j.Total = out.Next
	n, err := io.Copy(f, &progressReader{Reader: out.Body, ctx: ctx, service: s, job: j.ID, total: j.Total, offset: offset})
	j.Bytes = offset + n
	if err != nil || j.Bytes != j.Total {
		return errors.Join(corefs.ErrOutcomeUnknown, err)
	}
	if err = f.Sync(); err != nil {
		return err
	}
	kind := "export"
	switch j.Action {
	case "reimage":
		kind = "backup"
	case "migrate":
		kind = "migration"
	}
	a, err := s.saveArchive(ctx, f, j.ArtifactID, c.Name+".zip", kind, c.ID)
	if err != nil {
		return err
	}
	j.Digest = a.Digest
	f.Close()
	os.Remove(file)
	_, _ = src.Call(ctx, node.Request{Op: "discard", Path: j.ID}, nil)
	return nil
}
func (s *Service) restore(ctx context.Context, j *spec.Job, img *spec.Image, dst node.Client) error {
	st, err := s.ctl.Snapshot(ctx)
	if err != nil {
		return err
	}
	current := st.Containers[j.Target]
	if j.Action == "migrate" && current != nil && !canSwitch(current, j) {
		return errMigrationCancelled
	}
	if current == nil || current.BindingVersion != j.Binding || current.Grant != "active" {
		return fs.ErrPermission
	}
	a := st.Artifacts[j.ArtifactID]
	if a == nil {
		return fs.ErrNotExist
	}
	j.Total = a.Size
	j.Bytes, err = s.sendObject(ctx, dst, j.ID, a.ID, a.Size, j)
	if err != nil {
		return err
	}
	q := node.Request{ID: j.Target, Op: "restore", Path: j.ID, To: a.Digest, Image: img, Binding: j.Binding}
	for _, id := range j.VolumeIDs {
		v := st.Volumes[id]
		if v == nil || v.ContainerID != j.Target {
			return fs.ErrInvalid
		}
		q.Volumes = append(q.Volumes, *v)
	}
	if _, err = dst.Call(ctx, q, nil); err != nil {
		return err
	}
	if err = s.ctl.Apply(ctx, func(st *spec.State) error {
		n := st.Nodes[j.Destination]
		if n == nil {
			return fs.ErrNotExist
		}
		if !slices.Contains(n.ImageIDs, img.ID) {
			n.ImageIDs = append(n.ImageIDs, img.ID)
		}
		return nil
	}); err != nil {
		return errors.Join(corefs.ErrOutcomeUnknown, err)
	}
	_, _ = dst.Call(ctx, node.Request{Op: "discard", Path: j.ID}, nil)
	return nil
}

// Progress is informational. Resume always uses the receiver's actual offset.
type progressReader struct {
	io.Reader
	ctx           context.Context
	service       *Service
	job           string
	total, offset int64
	last          time.Time
}

func (r *progressReader) Read(b []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	n, err := r.Reader.Read(b)
	r.offset += int64(n)
	if time.Since(r.last) >= time.Second || err == io.EOF {
		r.last = time.Now()
		_ = r.service.ctl.Apply(r.ctx, func(st *spec.State) error {
			if j := st.Jobs[r.job]; j != nil && j.State == "running" {
				j.Total = r.total
				j.Bytes = r.offset
			}
			return nil
		})
	}
	return n, err
}
