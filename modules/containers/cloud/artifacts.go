package container

import (
	"archive/zip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"io/fs"
	"os"
	"slices"
	"time"

	"clara/internal/selected/billing/cloud"
	"clara/internal/selected/containers/cloud/control/ledger"
	"clara/internal/selected/containers/cloud/node"
	"clara/internal/selected/containers/cloud/spec"
	corefs "clara/pkg/tool/fs"
	"github.com/ClarkQAQ/podkit/oci"
	"github.com/ClarkQAQ/podkit/storage"
)

func (s *Service) Load(ctx context.Context, op, name, platform string, src io.Reader) (any, error) {
	switch op {
	case "loadImage", "pull":
		return s.image(ctx, name, platform, src)
	case "loadArtifact":
		f, err := s.temp()
		if err != nil {
			return nil, err
		}
		defer os.Remove(f.Name())
		defer f.Close()
		if _, err = io.Copy(f, src); err != nil {
			return nil, err
		}
		return s.saveArchive(ctx, f, randomID(), name, "upload", "")
	default:
		return nil, fs.ErrInvalid
	}
}
func (s *Service) image(ctx context.Context, name, platform string, src io.Reader) (*spec.Image, error) {
	folder, err := os.MkdirTemp(s.dir, ".image-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(folder)
	opts := oci.Options{Home: storage.Home(folder), Platform: platform}
	var img *oci.Image
	if src == nil {
		opts.Pull = oci.PullAlways
		img, err = oci.Pull(ctx, name, opts)
	} else {
		img, err = oci.Load(ctx, src, opts)
	}
	if err != nil {
		return nil, err
	}
	defer img.Close()
	digest := img.Digest()
	lock := s.lock("image-" + digest)
	lock.Lock()
	defer lock.Unlock()
	st, err := s.ctl.Snapshot(ctx)
	if err != nil {
		return nil, err
	}
	for _, existing := range st.Images {
		if existing.Digest == digest && existing.Platform == img.Platform() {
			return existing, nil
		}
	}
	opts.Platform = img.Platform()
	opts.Pull = oci.PullNever
	f, err := s.temp()
	if err != nil {
		return nil, err
	}
	defer os.Remove(f.Name())
	defer f.Close()
	if err = oci.Save(ctx, digest, f, opts); err != nil {
		return nil, err
	}
	result := &spec.Image{ID: randomID(), Name: name, Platform: img.Platform(), Digest: digest}
	result.Size, result.Checksum, err = s.publish(ctx, result.ID, f)
	if err != nil {
		return nil, err
	}
	err = s.change(ctx, func(st *spec.State) error { st.Images[result.ID] = result; return nil })
	if err != nil {
		_ = s.blobs.RemoveContainerObject(context.WithoutCancel(ctx), result.ID)
	}
	s.signal()
	return result, err
}
func (s *Service) publish(ctx context.Context, id string, f *os.File) (int64, string, error) {
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return 0, "", err
	}
	hash := sha256.New()
	n, err := io.Copy(hash, f)
	if err != nil {
		return 0, "", err
	}
	sum := hex.EncodeToString(hash.Sum(nil))
	if _, err = f.Seek(0, io.SeekStart); err != nil {
		return 0, "", err
	}
	return n, sum, s.blobs.PutContainerObject(ctx, id, f, n, sum)
}
func (s *Service) saveArchive(ctx context.Context, f *os.File, id, name, kind, container string) (*spec.Artifact, error) {
	z, err := zip.OpenReader(f.Name())
	if err != nil {
		return nil, err
	}
	defer z.Close()
	if _, err = node.ReadManifest(&z.Reader); err != nil {
		return nil, err
	}
	if _, err = fs.Stat(&z.Reader, "image.tar"); err != nil {
		return nil, err
	}
	for _, entry := range z.File {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		file, err := entry.Open()
		if err != nil {
			return nil, err
		}
		_, err = io.Copy(io.Discard, file)
		file.Close()
		if err != nil {
			return nil, err
		}
	}
	size, sum, err := s.publish(ctx, id, f)
	if err != nil {
		return nil, err
	}
	a := &spec.Artifact{ID: id, Name: name, ContainerID: container, Kind: kind, Size: size, Digest: sum}
	err = s.ctl.Apply(ctx, func(st *spec.State) error {
		hours := st.Settings.ExportHours
		if kind == "backup" {
			hours = st.Settings.BackupDays * 24
		}
		if hours > 0 {
			a.ExpiresAt = time.Now().Add(time.Duration(hours) * time.Hour).UnixMilli()
		}
		st.Artifacts[id] = a
		return nil
	})
	return a, err
}
func (s *Service) Object(ctx context.Context, id string, image bool, offset int64) (io.ReadCloser, int64, error) {
	st, err := s.ctl.Snapshot(ctx)
	if err != nil {
		return nil, 0, err
	}
	var size int64
	if image {
		img := st.Images[id]
		if img == nil {
			return nil, 0, fs.ErrNotExist
		}
		size = img.Size
	} else {
		a := st.Artifacts[id]
		if a == nil || a.ExpiresAt > 0 && a.ExpiresAt <= time.Now().UnixMilli() {
			return nil, 0, fs.ErrNotExist
		}
		size = a.Size
	}
	if offset < 0 || offset > size {
		return nil, size, fs.ErrInvalid
	}
	r, err := s.blobs.OpenContainerObject(ctx, id, size, offset)
	return r, size, err
}
func (s *Service) removeObject(ctx context.Context, id string, image bool) error {
	lock := s.lock("object-" + id)
	lock.Lock()
	defer lock.Unlock()
	var cached []string
	var img *spec.Image
	err := s.ctl.ApplyCatalog(ctx, func(st *spec.State, settings billing.Settings) error {
		if image {
			if settings.UsesContainerImage(id) {
				return busy
			}
			for _, j := range st.Jobs {
				if j.ImageID == id && j.State != "failed" && j.State != "done" {
					return busy
				}
			}
			img = st.Images[id]
			if img == nil {
				return fs.ErrNotExist
			}
			if st.Settings.DefaultImageID == id {
				return busy
			}
			for _, c := range st.Containers {
				if c.ImageID == id || c.Policy.ImageID == id {
					return busy
				}
			}
			for _, holds := range st.Holds {
				for _, h := range holds {
					if h.ImageID == id {
						return busy
					}
				}
			}
			for _, n := range st.Nodes {
				if slices.Contains(n.ImageIDs, id) {
					cached = append(cached, n.ID)
					n.ImageIDs = slices.DeleteFunc(n.ImageIDs, func(v string) bool { return v == id })
				}
			}
			delete(st.Images, id)
		} else {
			if st.Artifacts[id] == nil {
				return fs.ErrNotExist
			}
			for _, j := range st.Jobs {
				if j.ArtifactID == id && j.State != "done" && j.State != "failed" {
					return busy
				}
			}
			delete(st.Artifacts, id)
		}
		return nil
	})
	if err != nil {
		return err
	}
	for _, n := range cached {
		if client := s.client(n); client != nil {
			_, _ = client.Call(ctx, node.Request{Op: "unload", Image: img}, nil)
		}
	}
	return s.blobs.RemoveContainerObject(ctx, id)
}
func (s *Service) distribute(ctx context.Context, id string, img *spec.Image) error {
	lock := s.lock("object-" + img.ID)
	lock.Lock()
	defer lock.Unlock()
	st, err := s.ctl.Snapshot(ctx)
	if err != nil {
		return err
	}
	n := st.Nodes[id]
	if n == nil || st.Images[img.ID] == nil {
		return fs.ErrNotExist
	}
	if slices.Contains(n.ImageIDs, img.ID) {
		return nil
	}
	client := s.client(id)
	if client == nil {
		return offline
	}
	key := "image:" + id + ":" + img.ID
	if err = s.ctl.Apply(ctx, func(st *spec.State) error { return ledger.ReserveImage(st, key, id, img.ID) }); err != nil {
		return err
	}
	defer func() {
		_ = s.ctl.Apply(context.WithoutCancel(ctx), func(st *spec.State) error { delete(st.Holds, key); return nil })
	}()
	transfer := "image-" + img.ID
	if _, err = s.sendObject(ctx, client, transfer, img.ID, img.Size, nil); err != nil {
		return err
	}
	if _, err = client.Call(ctx, node.Request{Op: "load", Path: transfer, Image: img}, nil); err != nil {
		return err
	}
	_, _ = client.Call(ctx, node.Request{Op: "discard", Path: transfer}, nil)
	return s.ctl.Apply(ctx, func(st *spec.State) error {
		n := st.Nodes[id]
		if n == nil || s.client(id) != client {
			return offline
		}
		if !slices.Contains(n.ImageIDs, img.ID) {
			n.ImageIDs = append(n.ImageIDs, img.ID)
		}
		return nil
	})
}
func (s *Service) importContainer(ctx context.Context, archive string, in spec.Container) (any, error) {
	src, _, err := s.Object(ctx, archive, false, 0)
	if err != nil {
		return nil, err
	}
	defer src.Close()
	f, err := s.temp()
	if err != nil {
		return nil, err
	}
	defer os.Remove(f.Name())
	defer f.Close()
	if _, err = io.Copy(f, src); err != nil {
		return nil, err
	}
	z, err := zip.OpenReader(f.Name())
	if err != nil {
		return nil, err
	}
	defer z.Close()
	m, err := node.ReadManifest(&z.Reader)
	if err != nil {
		return nil, err
	}
	image, err := z.Open("image.tar")
	if err != nil {
		return nil, err
	}
	defer image.Close()
	img, err := s.image(ctx, m.Image.Name, m.Image.Platform, image)
	if err != nil {
		return nil, err
	}
	if img.Digest != m.Image.Digest {
		return nil, errors.New("container_image_digest_mismatch")
	}
	p := m.Policy
	p.NodeID = in.Policy.NodeID
	p.NodeIDs = nil
	p.AutoMigrate = false
	p.ImageID = img.ID
	p.Count = 1
	p.Normalize()
	if err := p.Valid(); err != nil {
		return nil, err
	}
	now := time.Now().UnixMilli()
	if in.ValidUntil > 0 && in.ValidUntil <= now {
		return nil, fs.ErrInvalid
	}
	c := &spec.Container{ID: randomID(), AccountID: in.AccountID, Name: in.Name, CreatedAt: now, ValidUntil: in.ValidUntil, RetentionDays: in.RetentionDays, Policy: p, Source: "manual", Grant: "active", Status: "pending", Desired: "stopped", Revision: 1, GrantVersion: 1}
	if p.Start == "immediate" || p.AlwaysRunning {
		c.Desired = "running"
	}
	err = s.change(ctx, func(st *spec.State) error {
		if st.Nodes[p.NodeID] == nil {
			return invalidNode
		}
		if st.Artifacts[archive] == nil {
			return fs.ErrNotExist
		}
		st.Containers[c.ID] = c
		ledger.Schedule(st, now)
		if c.NodeID == "" {
			return ledger.ErrCapacity
		}
		j := newJob(st, "import", c, img.ID)
		j.ArtifactID = archive
		j.Destination = c.NodeID
		for _, v := range m.Volumes {
			v.ID = randomID()
			v.ContainerID = c.ID
			v.NodeID = c.NodeID
			if v.SizeMiB <= 0 || !ledger.Fits(st, st.Nodes[c.NodeID], 0, 0, v.SizeMiB) {
				return ledger.ErrCapacity
			}
			j.VolumeIDs = append(j.VolumeIDs, v.ID)
			st.Volumes[v.ID] = &v
		}
		return nil
	})
	if err == nil {
		s.signal()
	}
	return c, err
}

func (s *Service) sendObject(ctx context.Context, dst node.Client, transfer, id string, size int64, job *spec.Job) (int64, error) {
	out, err := dst.Call(ctx, node.Request{Op: "offset", Path: transfer}, nil)
	if err != nil {
		return 0, err
	}
	if job != nil {
		job.Bytes = out.Next
		if err = s.jobState(ctx, job, "receiving"); err != nil {
			return out.Next, err
		}
	}
	if out.Next == size {
		return size, nil
	}
	if out.Next < 0 || out.Next > size {
		return 0, fs.ErrInvalid
	}
	src, err := s.blobs.OpenContainerObject(ctx, id, size, out.Next)
	if err != nil {
		return 0, err
	}
	defer src.Close()
	var source io.Reader = src
	if job != nil {
		source = &progressReader{Reader: src, ctx: ctx, service: s, job: job.ID, total: size, offset: out.Next}
	}
	result, err := s.transfer(ctx, dst, node.Request{Op: "receive", Path: transfer, Offset: out.Next}, source)
	if err != nil {
		return out.Next, err
	}
	if result.Next != size {
		return result.Next, errors.Join(corefs.ErrOutcomeUnknown, io.ErrUnexpectedEOF)
	}
	return size, nil
}
