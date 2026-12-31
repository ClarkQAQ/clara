package node

import (
	"archive/zip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"clara/internal/selected/containers/cloud/spec"
	corefs "clara/pkg/tool/fs"
	"github.com/ClarkQAQ/podkit"
	"github.com/ClarkQAQ/podkit/oci"
)

// Manifest is independent of control-plane grant and account identifiers.
type Manifest struct {
	Version int
	Name    string
	Policy  spec.Policy
	Volumes []spec.Volume
	Image   spec.Image
}

func (w *Worker) storage(ctx context.Context, q Request, src io.Reader) (out Reply, err error) {
	switch q.Op {
	case "hello":
		images, err := oci.ListImages(w.home)
		if err != nil {
			return out, err
		}
		for _, img := range images {
			out.Images = append(out.Images, img.Digest)
		}
		return out, nil
	case "load":
		if q.Path != "" {
			if !validID(q.Path) {
				return out, fs.ErrInvalid
			}
			name := w.home.Path("transfer-" + q.Path)
			if q.Image.Checksum != "" {
				if err = verify(name, q.Image.Checksum); err != nil {
					os.Remove(name)
					return out, err
				}
			}
			f, err := os.Open(name)
			if err != nil {
				return out, err
			}
			defer f.Close()
			src = f
		}
		img, err := oci.Load(ctx, src, oci.Options{Home: w.home, Platform: q.Image.Platform})
		if err != nil {
			return out, err
		}
		defer img.Close()
		if img.Digest() != q.Image.Digest {
			return out, errors.New("container_image_digest_mismatch")
		}
		return out, nil
	case "unload":
		_, err = oci.RemoveImagePlatform(w.home, q.Image.Digest, q.Image.Platform)
		return out, err
	case "dropVolume":
		if !validID(q.ID) {
			return out, fs.ErrInvalid
		}
		return out, os.RemoveAll(w.home.Path("volumes/" + q.ID))
	}
	if !validID(q.Path) {
		return out, fs.ErrInvalid
	}
	file := w.home.Path("transfer-" + q.Path)
	switch q.Op {
	case "discard":
		return out, errors.Join(os.RemoveAll(file), os.RemoveAll(w.home.Path("previous-"+q.Path)))
	case "rollback":
		return out, w.rollback(q)
	case "offset":
		info, err := os.Stat(file)
		if errors.Is(err, fs.ErrNotExist) {
			return out, nil
		}
		if err != nil {
			return out, err
		}
		out.Next = info.Size()
		return out, nil
	case "receive":
		f, err := os.OpenFile(file, os.O_CREATE|os.O_WRONLY, 0600)
		if err != nil {
			return out, err
		}
		defer f.Close()
		end, err := f.Seek(0, io.SeekEnd)
		if err != nil {
			return out, err
		}
		if end != q.Offset {
			return out, errors.New("transfer_offset_changed")
		}
		n, err := io.Copy(f, src)
		out.Next = end + n
		return out, errors.Join(err, f.Sync())
	case "restore":
		return out, w.restoreOnce(ctx, file, q)
	default:
		return out, fs.ErrInvalid
	}
}
func verify(name, sum string) error {
	f, err := os.Open(name)
	if err != nil {
		return err
	}
	defer f.Close()
	hash := sha256.New()
	if _, err := io.Copy(hash, f); err != nil {
		return err
	}
	if hex.EncodeToString(hash.Sum(nil)) != sum {
		return errors.New("container_archive_digest_mismatch")
	}
	return nil
}
func (i *instance) archive(ctx context.Context, q Request) (out Reply, err error) {
	i.mu.Lock()
	defer i.mu.Unlock()
	if q.Op == "purge" || q.Op == "reimage" {
		r, err := i.worker.receipt(q.ID)
		if err != nil {
			return out, err
		}
		if r.Job == q.Path && r.Op == q.Op && r.Binding == q.Binding+1 {
			return out, nil
		}
		if r.Binding > q.Binding {
			return out, errors.New("stale_container_binding")
		}
	}
	if i.c.BindingVersion > q.Binding || i.c.Revision > q.Revision || i.views > 0 || i.busy > 0 {
		return out, errors.New("container_busy")
	}
	home := i.worker.home
	dir := home.Path("containers/" + q.ID)
	if q.Op == "purge" || q.Op == "reimage" {
		i.stop(q.Op)
		if q.Op == "reimage" {
			if err := i.replaceImage(ctx, q, dir); err != nil {
				return out, err
			}
		} else {
			if err := os.RemoveAll(dir); err != nil {
				return out, err
			}
			for _, v := range q.Volumes {
				if !validID(v.ID) {
					return out, fs.ErrInvalid
				}
				if err := os.RemoveAll(home.Path("volumes/" + v.ID)); err != nil {
					return out, err
				}
			}
		}
		if err := i.worker.record(q.ID, receipt{q.Binding + 1, q.Path, q.Op}); err != nil {
			return out, errors.Join(err, corefs.ErrOutcomeUnknown)
		}
		i.c.BindingVersion = q.Binding + 1
		return out, nil
	}
	if !validID(q.Path) {
		return out, fs.ErrInvalid
	}
	i.stop("maintenance")
	if i.stopErr != nil {
		return out, i.stopErr
	}
	file := home.Path("transfer-" + q.Path)
	if _, err := os.Stat(file); errors.Is(err, fs.ErrNotExist) {
		tmp, err := os.CreateTemp(string(home), ".snapshot-")
		if err != nil {
			return out, err
		}
		defer os.Remove(tmp.Name())
		err = i.pack(ctx, dir, tmp)
		if err = errors.Join(err, tmp.Sync(), tmp.Close()); err != nil {
			return out, err
		}
		if err = os.Rename(tmp.Name(), file); err != nil {
			return out, err
		}
	}
	f, err := os.Open(file)
	if err != nil {
		return out, err
	}
	info, err := f.Stat()
	if err != nil {
		f.Close()
		return out, err
	}
	out.Next = info.Size()
	if q.Offset < 0 || q.Offset > out.Next {
		f.Close()
		return out, fs.ErrInvalid
	}
	out.Body = stream{io.NewSectionReader(f, q.Offset, out.Next-q.Offset), f}
	return out, nil
}
func addFile(z *zip.Writer, name, src string) error {
	f, err := os.Open(src)
	if err != nil {
		return err
	}
	defer f.Close()
	dst, err := z.CreateHeader(&zip.FileHeader{Name: name, Method: zip.Store})
	if err != nil {
		return err
	}
	_, err = io.Copy(dst, f)
	return err
}
func layerFile(name string) bool {
	if name == "image.json" || name == "root.ugfs" || name == "startup.log" {
		return true
	}
	s, ok := strings.CutSuffix(name, ".extent")
	if !ok {
		return false
	}
	_, err := hex.DecodeString(s)
	return len(s) == 64 && err == nil
}
func (i *instance) pack(ctx context.Context, dir string, dst io.Writer) error {
	z := zip.NewWriter(dst)
	manifest := Manifest{Version: 1, Name: i.c.Name, Policy: i.c.Policy, Image: i.image, Volumes: i.volumes}
	f, err := z.Create("manifest.json")
	if err != nil {
		return err
	}
	if err = json.NewEncoder(f).Encode(manifest); err != nil {
		return err
	}
	f, err = z.CreateHeader(&zip.FileHeader{Name: "image.tar", Method: zip.Store})
	if err != nil {
		return err
	}
	if err = oci.Save(ctx, i.image.Digest, f, oci.Options{Home: i.worker.home, Platform: i.image.Platform, Pull: oci.PullNever}); err != nil {
		return err
	}
	entries, err := os.ReadDir(dir)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	for _, e := range entries {
		if err := ctx.Err(); err != nil {
			return err
		}
		if layerFile(e.Name()) {
			if err := addFile(z, "layer/"+e.Name(), filepath.Join(dir, e.Name())); err != nil {
				return err
			}
		}
	}
	for idx, v := range i.volumes {
		dir := i.worker.home.Path("volumes/" + v.ID)
		if _, err := os.Stat(dir); errors.Is(err, fs.ErrNotExist) {
			continue
		}
		dst, err := z.CreateHeader(&zip.FileHeader{Name: fmt.Sprintf("volumes/%d.tar", idx), Method: zip.Store})
		if err != nil {
			return err
		}
		if err = podkit.ExportVolume(ctx, dir, dst); err != nil {
			return err
		}
	}
	return z.Close()
}
func ReadManifest(z *zip.Reader) (Manifest, error) {
	var m Manifest
	f, err := z.Open("manifest.json")
	if err != nil {
		return m, err
	}
	defer f.Close()
	if err = json.NewDecoder(f).Decode(&m); err != nil {
		return m, err
	}
	if m.Version != 1 || m.Image.Digest == "" || m.Image.Platform == "" {
		return m, fs.ErrInvalid
	}
	return m, m.Policy.Valid()
}
func (w *Worker) restore(ctx context.Context, file string, q Request) (result error) {
	if !validID(q.ID) {
		return fs.ErrInvalid
	}
	z, err := zip.OpenReader(file)
	if err != nil {
		return err
	}
	defer z.Close()
	m, err := ReadManifest(&z.Reader)
	if err != nil {
		return err
	}
	if len(m.Volumes) != len(q.Volumes) || q.Image.Digest != m.Image.Digest {
		return fs.ErrInvalid
	}
	f, err := z.Open("image.tar")
	if err != nil {
		return err
	}
	_, err = w.storage(ctx, Request{Op: "load", Image: q.Image}, f)
	f.Close()
	if err != nil {
		return err
	}
	stage, err := os.MkdirTemp(string(w.home), ".import-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(stage)
	layer := filepath.Join(stage, "layer")
	if err = os.Mkdir(layer, 0700); err != nil {
		return err
	}
	var moves [][2]string
	for _, e := range z.File {
		name, ok := strings.CutPrefix(e.Name, "layer/")
		if !ok {
			continue
		}
		if !layerFile(name) {
			return fs.ErrInvalid
		}
		in, err := e.Open()
		if err != nil {
			return err
		}
		out, err := os.OpenFile(filepath.Join(layer, name), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		if err != nil {
			in.Close()
			return err
		}
		_, err = io.Copy(out, in)
		if err = errors.Join(err, in.Close(), out.Sync(), out.Close()); err != nil {
			return err
		}
	}
	if _, err = os.Stat(filepath.Join(layer, "image.json")); err == nil {
		if err = os.WriteFile(filepath.Join(layer, "root.ugfs.uglock"), nil, 0600); err != nil {
			return err
		}
		moves = append(moves, [2]string{layer, w.home.Path("containers/" + q.ID)})
	}
	for idx, v := range q.Volumes {
		if !validID(v.ID) || v.Path != m.Volumes[idx].Path {
			return fs.ErrInvalid
		}
		f, err := z.Open(fmt.Sprintf("volumes/%d.tar", idx))
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return err
		}
		dir := filepath.Join(stage, "volume-"+v.ID)
		err = podkit.ImportVolume(ctx, dir, f)
		f.Close()
		if err != nil {
			return err
		}
		moves = append(moves, [2]string{dir, w.home.Path("volumes/" + v.ID)})
	}
	var committed []string
	defer func() {
		if result != nil {
			for _, dir := range committed {
				os.RemoveAll(dir)
			}
		}
	}()
	for _, move := range moves {
		if err := publishDir(move[0], move[1], q.Path); err != nil {
			return err
		}
		committed = append(committed, move[1])
	}
	if slices.Contains(committed, w.home.Path("containers/"+q.ID)) {
		view, err := oci.OpenFiles(ctx, "", oci.Options{Home: w.home, Name: q.ID, PinnedDigest: q.Image.Digest, Platform: q.Image.Platform}, podkit.Config{})
		if err != nil {
			return err
		}
		return view.Close()
	}
	return nil
}
