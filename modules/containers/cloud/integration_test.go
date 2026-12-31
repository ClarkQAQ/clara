package container_test

import (
	"archive/tar"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"clara/internal/config"
	"clara/internal/selected/containers/cloud"
	"clara/internal/selected/containers/cloud/node"
	"clara/internal/selected/containers/cloud/spec"
	"clara/internal/selected/devices/cloud"
	"clara/internal/selected/storage/cloud"
	"clara/internal/selected/storage/cloud/agentfs"
	"clara/internal/testutil"
	"clara/internal/testutil/billingfixture"
	corefs "clara/pkg/tool/fs"
)

func requireOK(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}
func fixture(t *testing.T) (*container.Service, agentfs.Files) {
	t.Helper()
	root := t.TempDir()
	db, err := testutil.Open(t.Context(), root)
	requireOK(t, err)
	t.Cleanup(func() { db.Close() })
	requireOK(t, testutil.Account(t.Context(), db, "owner", "owner@example.test"))
	billingfixture.Enable(t, db, 8<<20)
	blobs, err := blob.New(t.Context(), db, config.Env{DataRoot: root, BlobBackend: "localfs", MaxFileBytes: 8 << 20, TrashRetention: time.Hour})
	requireOK(t, err)
	t.Cleanup(blobs.Close)
	s, err := container.New(t.Context(), db, blobs, t.TempDir())
	requireOK(t, err)
	t.Cleanup(s.Close)
	return s, agentfs.Files{Store: blobs, Devices: &device.Service{DB: db, Containers: s}, Account: "owner", Cwd: "local:///mnt", RemoteAllowed: true}
}
func image(t *testing.T, s *container.Service, data string) *spec.Image {
	t.Helper()
	var b bytes.Buffer
	z := tar.NewWriter(&b)
	requireOK(t, z.WriteHeader(&tar.Header{Name: "hello", Mode: 0644, Size: int64(len(data))}))
	_, err := z.Write([]byte(data))
	requireOK(t, err)
	requireOK(t, z.Close())
	out, err := s.Load(t.Context(), "loadImage", "fixture", "linux/arm64", &b)
	requireOK(t, err)
	return out.(*spec.Image)
}
func action(t *testing.T, s *container.Service, op, id string, data any) any {
	t.Helper()
	raw, err := json.Marshal(data)
	requireOK(t, err)
	result, err := s.Action(t.Context(), "owner", true, op, id, string(raw))
	requireOK(t, err)
	return result
}
func until(t *testing.T, s *container.Service, ok func(spec.State) bool) spec.State {
	t.Helper()
	end := time.Now().Add(15 * time.Second)
	for {
		st := action(t, s, "list", "", nil).(spec.State)
		if ok(st) {
			return st
		}
		if time.Now().After(end) {
			raw, _ := json.Marshal(st)
			t.Fatalf("container reconciliation timed out: %s", raw)
		}
		time.Sleep(30 * time.Millisecond)
	}
}
func assign(t *testing.T, s *container.Service, img *spec.Image) string {
	t.Helper()
	c := spec.Container{AccountID: "owner", Name: "workspace", RetentionDays: 7, Policy: spec.Policy{NodeID: "builtin", CPUs: 1, MemoryMiB: 256, DiskMiB: 512, ImageID: img.ID, Offline: true}}
	id := action(t, s, "create", "", c).(map[string]string)["id"]
	until(t, s, func(st spec.State) bool { return st.Containers[id].Status == "stopped" })
	return id
}
func reverse(t *testing.T, s *container.Service) string {
	t.Helper()
	registration := action(t, s, "node", "", spec.Node{Name: "external", CPUs: 2, MemoryMiB: 2048, DiskMiB: 4096}).(map[string]string)
	srv := httptest.NewServer(http.HandlerFunc(s.Connect))
	t.Cleanup(srv.Close)
	worker, err := node.New(t.TempDir())
	requireOK(t, err)
	t.Cleanup(worker.Close)
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() {
		defer close(done)
		worker.Connect(ctx, srv.URL, registration["id"], registration["token"], func(err error) { t.Log(err) })
	}()
	t.Cleanup(func() { cancel(); <-done })
	until(t, s, func(st spec.State) bool { return st.Nodes[registration["id"]].Online })
	return registration["id"]
}
func TestDirectNodeActions(t *testing.T) {
	s, _ := fixture(t)
	ctx := t.Context()
	img := image(t, s, "base")
	for _, op := range []string{"pool", "removePool", "distribute", "create", "import"} {
		body := `{"name":"test","accountId":"owner","poolId":"default","policy":{"poolIds":["default"],"cpus":1,"memoryMiB":256,"diskMiB":512}}`
		if _, err := s.Action(ctx, "owner", true, op, img.ID, body); err == nil {
			t.Fatalf("accepted obsolete %s action", op)
		}
	}
	remote := reverse(t, s)
	action(t, s, "distribute", img.ID, map[string]string{"nodeId": remote})
	st := action(t, s, "list", "", nil).(spec.State)
	if len(st.Nodes["builtin"].ImageIDs) != 0 || !slices.Equal(st.Nodes[remote].ImageIDs, []string{img.ID}) {
		t.Fatal("image distribution did not target only the selected node")
	}
	c := spec.Container{AccountID: "owner", Name: "workspace", Policy: spec.Policy{CPUs: 1, MemoryMiB: 256, DiskMiB: 512, ImageID: img.ID, NodeID: remote}}
	id := action(t, s, "create", "", c).(map[string]string)["id"]
	st = until(t, s, func(st spec.State) bool { return st.Containers[id].Status == "stopped" })
	if st.Containers[id].NodeID != remote {
		t.Fatal("manual workspace ignored the selected node")
	}
	c.Policy.NodeID = "builtin"
	raw, err := json.Marshal(c)
	requireOK(t, err)
	if _, err := s.Action(ctx, "owner", true, "update", id, string(raw)); err == nil {
		t.Fatal("changed a binding without migrating the workspace")
	}
}

func TestWorkspaceLifecycle(t *testing.T) {
	s, files := fixture(t)
	ctx, cancel := context.WithTimeout(t.Context(), 45*time.Second)
	defer cancel()
	id := assign(t, s, image(t, s, "base"))
	root := corefs.Path("container://" + id + "/")
	read := func(p corefs.Path, want string) {
		t.Helper()
		b, err := files.ReadFile(ctx, p, 0)
		requireOK(t, err)
		if string(b) != want {
			t.Fatalf("%s = %q, want %q", p, b, want)
		}
	}
	read(root+"hello", "base")
	if _, err := s.Action(ctx, "other", false, "start", id, "{}"); !errors.Is(err, fs.ErrNotExist) {
		t.Fatal(err)
	}
	if _, err := s.Action(ctx, "owner", false, "delete", id, "{}"); !errors.Is(err, fs.ErrPermission) {
		t.Fatal(err)
	}
	st := action(t, s, "list", "", nil).(spec.State)
	if st.Containers[id].RunID != "" {
		t.Fatal("offline read woke container")
	}
	action(t, s, "volume", "", spec.Volume{NodeID: "builtin", Name: "data", SizeMiB: 32, ContainerID: id, Path: "/data", Retain: true})
	_, err := files.WriteFile(ctx, root+"test", []byte("edited"), corefs.WriteOptions{})
	requireOK(t, err)
	read(root+"test", "edited")
	_, err = files.WriteFile(ctx, root+"data/a", []byte("volume"), corefs.WriteOptions{})
	requireOK(t, err)
	requireOK(t, files.Transfer(ctx, root+"data/a", root+"moved", corefs.TransferOptions{Move: true}))
	read(root+"moved", "volume")
	requireOK(t, files.Transfer(ctx, root+"moved", root+"data/a", corefs.TransferOptions{Move: true}))
	requireOK(t, files.Transfer(ctx, root+"test", "local:///mnt/copied", corefs.TransferOptions{}))
	read("local:///mnt/copied", "edited")
	requireOK(t, files.MkdirAll(ctx, root+"change/old", 0755))
	requireOK(t, files.Transfer(ctx, "local:///mnt/copied", root+"change", corefs.TransferOptions{Overwrite: true}))
	read(root+"change", "edited")
	requireOK(t, files.Transfer(ctx, root+"data", "local:///mnt/copied", corefs.TransferOptions{Overwrite: true}))
	read("local:///mnt/copied/a", "volume")
	action(t, s, "stop", id, nil)
	until(t, s, func(st spec.State) bool { return st.Containers[id].Status == "stopped" })
	read(root+"test", "edited")
	read(root+"data/a", "volume")
	if err := files.Transfer(ctx, root+"test", "local:///mnt/copied", corefs.TransferOptions{Move: true, Overwrite: true}); err == nil {
		t.Fatal("manual stop permitted move")
	}
	if _, err := files.WriteFile(ctx, root+"blocked", []byte("bad"), corefs.WriteOptions{}); err == nil {
		t.Fatal("manual stop permitted write")
	}
	target := reverse(t, s)
	action(t, s, "migrate", id, map[string]string{"nodeId": target})
	until(t, s, func(st spec.State) bool {
		for _, j := range st.Jobs {
			if j.State == "failed" {
				t.Fatal(j.Error)
			}
		}
		return st.Containers[id].NodeID == target && st.Containers[id].Policy.NodeID == target && st.Containers[id].Wait == ""
	})
	read(root+"test", "edited")
	read(root+"data/a", "volume")
	action(t, s, "start", id, nil)
	until(t, s, func(st spec.State) bool { return st.Containers[id].Status == "running" })
	payload := strings.Repeat("abcd", 350000)
	_, err = files.WriteFile(ctx, root+"remote", []byte(payload), corefs.WriteOptions{})
	requireOK(t, err)
	read(root+"remote", payload)
	requireOK(t, files.Transfer(ctx, root+"test", "local:///mnt/retired", corefs.TransferOptions{Move: true}))
	read("local:///mnt/retired", "edited")
	entries, err := files.ReadDir(ctx, root)
	requireOK(t, err)
	for _, e := range entries {
		if strings.HasPrefix(e.Name, ".clara-") || e.Name == "test" {
			t.Fatalf("leftover: %v", e)
		}
	}
}

func TestRestoreReimageRetention(t *testing.T) {
	s, files := fixture(t)
	ctx, cancel := context.WithTimeout(t.Context(), 45*time.Second)
	defer cancel()
	img := image(t, s, "original")
	id := assign(t, s, img)
	root := corefs.Path("container://" + id + "/")
	action(t, s, "volume", "", spec.Volume{NodeID: "builtin", Name: "cache", SizeMiB: 32, ContainerID: id, Path: "/data", Retain: true})
	for _, name := range []string{"writable", "data/persistent"} {
		_, err := files.WriteFile(ctx, root+corefs.Path(name), []byte(name), corefs.WriteOptions{})
		requireOK(t, err)
	}
	job := action(t, s, "reimage", id, map[string]string{"imageId": image(t, s, "second").ID}).(*spec.Job)
	st := until(t, s, func(st spec.State) bool {
		if j := st.Jobs[job.ID]; j.State == "failed" {
			t.Fatal(j.Error)
		}
		return st.Jobs[job.ID].State == "done" && st.Containers[id].Status == "running"
	})
	backup := st.Artifacts[job.ArtifactID]
	if backup == nil || backup.Kind != "backup" || time.Until(time.UnixMilli(backup.ExpiresAt)) < 6*24*time.Hour {
		t.Fatal(backup)
	}
	if _, err := files.Stat(ctx, root+"writable"); !errors.Is(err, fs.ErrNotExist) {
		t.Fatal(err)
	}
	read := func(p corefs.Path, want string) {
		t.Helper()
		b, err := files.ReadFile(ctx, p, 0)
		requireOK(t, err)
		if string(b) != want {
			t.Fatalf("%s = %q, want %q", p, b, want)
		}
	}
	read(root+"hello", "second")
	read(root+"data/persistent", "data/persistent")
	imported := action(t, s, "import", backup.ID, spec.Container{AccountID: "owner", Name: "restored", RetentionDays: 7, Policy: spec.Policy{NodeID: "builtin"}}).(*spec.Container)
	until(t, s, func(st spec.State) bool {
		for _, j := range st.Jobs {
			if j.State == "failed" {
				t.Fatal(j.Error)
			}
		}
		c := st.Containers[imported.ID]
		return c != nil && c.Status == "stopped"
	})
	restored := corefs.Path("container://" + imported.ID + "/")
	read(restored+"hello", "original")
	read(restored+"writable", "writable")
	read(restored+"data/persistent", "data/persistent")
	if imported.ID == id {
		t.Fatal("import overwrote original")
	}
	grant := *st.Containers[id]
	grant.ValidUntil = time.Now().Add(-time.Second).UnixMilli()
	action(t, s, "update", id, grant)
	st = until(t, s, func(st spec.State) bool {
		return st.Containers[id].Grant == "retained" && st.Containers[id].Status == "stopped"
	})
	read(root+"hello", "second")
	requireOK(t, files.Transfer(ctx, root+"hello", "local:///mnt/out", corefs.TransferOptions{}))
	if err := files.Transfer(ctx, root+"hello", "local:///mnt/blocked", corefs.TransferOptions{Move: true}); err == nil {
		t.Fatal("move succeeded for retained source")
	}
	if _, err := files.Stat(ctx, "local:///mnt/blocked"); !errors.Is(err, fs.ErrNotExist) {
		t.Fatal(err)
	}
	grant = *st.Containers[id]
	grant.ValidUntil = 0
	action(t, s, "update", id, grant)
	until(t, s, func(st spec.State) bool { return st.Containers[id].Grant == "active" })
	action(t, s, "delete", id, nil)
	st = until(t, s, func(st spec.State) bool { return st.Containers[id] == nil })
	if len(st.Volumes) != 2 {
		t.Fatal(st.Volumes)
	}
	for _, v := range st.Volumes {
		if v.ContainerID == id {
			t.Fatal("retained volume not detached")
		}
	}
}
