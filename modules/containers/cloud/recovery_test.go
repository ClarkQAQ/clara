package container

import (
	"archive/tar"
	"bytes"
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"clara/internal/config"
	"clara/internal/selected/containers/cloud/control"
	"clara/internal/selected/containers/cloud/control/ledger"
	"clara/internal/selected/containers/cloud/node"
	"clara/internal/selected/containers/cloud/spec"
	"clara/internal/selected/storage/cloud"
	store "clara/internal/store/cloud"
	"clara/internal/testutil"
	corefs "clara/pkg/tool/fs"
)

// The worker commits the data before its reply is lost. Only the transport is
// simulated, so recovery must consult the real node offsets and job receipts.
type migrationClient struct {
	*node.Worker
	jobID                       string
	exports, receives           []int64
	restores, purges, rollbacks int
}

const interruptedAt = 317

func (n *migrationClient) Call(ctx context.Context, q node.Request, body io.Reader) (node.Reply, error) {
	if n.jobID == "" || q.Path != n.jobID {
		return n.Worker.Call(ctx, q, body)
	}
	if q.Op == "receive" {
		n.receives = append(n.receives, q.Offset)
		if len(n.receives) == 1 {
			body = io.LimitReader(body, interruptedAt)
		}
	}
	out, err := n.Worker.Call(ctx, q, body)
	if err != nil {
		return out, err
	}
	switch q.Op {
	case "export":
		n.exports = append(n.exports, q.Offset)
		if len(n.exports) == 1 {
			out.Body = struct {
				io.Reader
				io.Closer
			}{io.LimitReader(out.Body, interruptedAt), out.Body}
		}
	case "receive":
		if len(n.receives) == 1 {
			return node.Reply{}, corefs.ErrOutcomeUnknown
		}
	case "restore":
		n.restores++
		if n.restores == 1 {
			return node.Reply{}, corefs.ErrOutcomeUnknown
		}
	case "purge":
		n.purges++
		if n.purges == 1 {
			return node.Reply{}, corefs.ErrOutcomeUnknown
		}
	case "rollback":
		n.rollbacks++
	}
	return out, nil
}

func TestMigrationRecoveryAfterLostAcknowledgments(t *testing.T) {
	t.Run("commit", func(t *testing.T) { testMigrationRecovery(t, false) })
	t.Run("expireBeforeSwitch", func(t *testing.T) { testMigrationRecovery(t, true) })
}

func testMigrationRecovery(t *testing.T, expireBeforeSwitch bool) {
	ctx, cancel := context.WithTimeout(t.Context(), 45*time.Second)
	defer cancel()
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	cfg := config.Env{DataRoot: t.TempDir(), BlobBackend: "localfs", MaxFileBytes: 8 << 20, TrashRetention: time.Hour}
	db, err := testutil.Open(ctx, cfg.DataRoot)
	check(err)
	check(testutil.Account(ctx, db, "owner", "owner@recovery.test"))
	blobs, err := blob.New(ctx, db, cfg)
	check(err)
	srcDir, dstDir, cloudDir := t.TempDir(), t.TempDir(), t.TempDir()
	src, dst := &migrationClient{}, &migrationClient{}
	closeNodes := func() {
		for _, client := range []*migrationClient{src, dst} {
			if client.Worker != nil {
				client.Close()
				client.Worker = nil
			}
		}
	}
	t.Cleanup(func() { closeNodes(); blobs.Close(); _ = db.Close() })
	var s *Service
	// Drive the job one attempt at a time. Reopen the same on-disk state between
	// attempts without a scheduler goroutine racing the assertions.
	restart := func() {
		t.Helper()
		if s != nil {
			closeNodes()
			blobs.Close()
			check(db.Close())
			db, err = store.Open(ctx, store.Config{DataRoot: cfg.DataRoot})
			check(err)
			blobs, err = blob.New(ctx, db, cfg)
			check(err)
		}
		src.Worker, err = node.New(srcDir)
		check(err)
		dst.Worker, err = node.New(dstDir)
		check(err)
		s = &Service{db: db, ctl: control.New(db), blobs: blobs, dir: cloudDir, ctx: ctx, clients: map[string]node.Client{"source": src, "target": dst}, waits: map[string]*wake{}, kick: make(chan struct{}, 1)}
		check(s.ctl.Apply(ctx, func(st *spec.State) error {
			for id := range s.clients {
				if st.Nodes[id] == nil {
					st.Nodes[id] = &spec.Node{ID: id, CPUs: 2, MemoryMiB: 1024, DiskMiB: 4096}
				}
				st.Nodes[id].Online = false
			}
			return nil
		}))
		check(s.online(ctx, "source", src))
		check(s.online(ctx, "target", dst))
		check(s.ctl.Reconcile(ctx))
	}
	restart()
	snapshot := func() spec.State { t.Helper(); st, err := s.ctl.Snapshot(ctx); check(err); return st }
	var archive bytes.Buffer
	tw := tar.NewWriter(&archive)
	check(tw.WriteHeader(&tar.Header{Name: "hello", Mode: 0644, Size: 4}))
	_, err = tw.Write([]byte("base"))
	check(err)
	check(tw.Close())
	img, err := s.image(ctx, "recovery", "linux/arm64", &archive)
	check(err)
	p := spec.Policy{CPUs: 1, MemoryMiB: 256, DiskMiB: 512, ImageID: img.ID, NodeID: "source", Offline: true, AlwaysRunning: true}
	assigned, err := s.assign(ctx, "", spec.Container{AccountID: "owner", Name: "Recovery", Policy: p, RetentionDays: 7}, false)
	check(err)
	id := assigned.(map[string]string)["id"]
	check(s.change(ctx, func(st *spec.State) error {
		return volume(st, "", spec.Volume{Name: "Data", ContainerID: id, NodeID: "source", SizeMiB: 16, Path: "/data"})
	}))
	check(s.sync(ctx, id))
	write := func(path, value string) {
		t.Helper()
		_, err := s.call(ctx, "owner", id, true, node.Request{Op: "write", Path: path, Mode: 0644}, bytes.NewBufferString(value))
		check(err)
	}
	read := func(path, want string) {
		t.Helper()
		result, err := s.call(ctx, "owner", id, false, node.Request{Op: "read", Path: path}, nil)
		check(err)
		got, err := io.ReadAll(result.Body)
		check(errors.Join(err, result.Body.Close()))
		if string(got) != want {
			t.Fatalf("%s: got %q, want %q", path, got, want)
		}
	}
	checkSourceData := func() {
		t.Helper()
		read("/hello", "base")
		read("/work", "layer")
		read("/data/report", "volume")
	}
	initial := snapshot()
	c := initial.Containers[id]
	if c.Status != "running" || c.NodeID != "source" {
		t.Fatalf("initial state: %+v", c)
	}
	v := attached(&initial, id)[0]
	write("/work", "layer")
	write("/data/report", "volume")
	oldLog := filepath.Join(srcDir, "containers", id, "startup.log")
	check(os.WriteFile(oldLog, []byte("previous output"), 0600))
	var jobID string
	check(s.change(ctx, func(st *spec.State) error {
		current := st.Containers[id]
		if err := ledger.Migrate(st, current, st.Nodes["target"]); err != nil {
			return err
		}
		jobID = newJob(st, "migrate", current, "").ID
		return nil
	}))
	src.jobID, dst.jobID = jobID, jobID
	attempt := func(phase, state string, switched bool) spec.State {
		t.Helper()
		s.process(ctx, jobID)
		st := snapshot()
		job := st.Jobs[jobID]
		if job == nil || job.State != state || job.Phase != phase {
			t.Fatalf("expected %s/%s, got %+v", phase, state, job)
		}
		current := st.Containers[id]
		nodeID, target, binding := "source", "target", c.BindingVersion
		if switched {
			nodeID, target, binding = "target", "", binding+1
		} else if phase == "rollback" {
			target = ""
		}
		if len(st.Containers) != 1 || len(st.Volumes) != 1 || current == nil || current.AccountID != c.AccountID || current.BindingVersion != binding || current.NodeID != nodeID || current.TargetNodeID != target || st.Volumes[v.ID] == nil || st.Volumes[v.ID].NodeID != nodeID || st.Volumes[v.ID].ContainerID != id {
			t.Fatalf("non-atomic binding: %+v, volume %+v", current, st.Volumes[v.ID])
		}
		if target != "" && !errors.Is(s.sync(ctx, id), busy) {
			t.Fatal("became writable during an unconfirmed migration")
		}
		return st
	}

	attempt("", "waiting", false)
	restart()
	attempt("receiving", "waiting", false)
	if !slices.Equal(src.exports, []int64{0, interruptedAt}) {
		t.Fatalf("source export restarted: %v", src.exports)
	}
	restart()
	received := attempt("receiving", "waiting", false)
	if !slices.Equal(dst.receives, []int64{0, interruptedAt}) || dst.restores != 1 {
		t.Fatalf("destination resume: %v, restores %d", dst.receives, dst.restores)
	}
	layer := filepath.Join(dstDir, "containers", id, "image.json")
	installed, err := os.Stat(layer)
	check(err)
	artifact := received.Artifacts[received.Jobs[jobID].ArtifactID]
	if artifact == nil || artifact.Size == 0 {
		t.Fatal("missing migration archive")
	}
	transfer := filepath.Join(dstDir, "transfer-"+jobID)
	checkCleanup := func(st spec.State, dir string, extra ...string) {
		t.Helper()
		if st.Artifacts[artifact.ID] != nil {
			t.Fatal("migration retained its archive record")
		}
		r, err := blobs.OpenContainerObject(ctx, artifact.ID, artifact.Size, 0)
		if r != nil {
			r.Close()
		}
		if !errors.Is(err, fs.ErrNotExist) {
			t.Fatalf("migration archive object: %v", err)
		}
		for _, path := range append(extra, filepath.Join(dir, "containers", id), filepath.Join(dir, "volumes", v.ID), transfer, filepath.Join(cloudDir, "export-"+jobID)) {
			if _, err := os.Stat(path); !errors.Is(err, fs.ErrNotExist) {
				t.Errorf("stale migration file %s: %v", path, err)
			}
		}
	}
	if expireBeforeSwitch {
		delete(s.clients, "target")
		check(s.ctl.Apply(ctx, func(st *spec.State) error {
			st.Nodes["target"].Online = false
			st.Containers[id].ValidUntil = time.Now().Add(-time.Second).UnixMilli()
			return nil
		}))
		check(s.ctl.Reconcile(ctx))
		checkRetained := func(st spec.State) {
			t.Helper()
			if st.Containers[id].Grant != "retained" || pending(&st, id) != nil {
				t.Fatalf("rollback blocked retained source: %+v", st.Containers[id])
			}
			checkSourceData()
			if _, err := s.call(ctx, "owner", id, true, node.Request{Op: "write", Path: "/work"}, bytes.NewBufferString("lost")); !errors.Is(err, readOnly) {
				t.Fatalf("retained write: %v", err)
			}
			if current := snapshot().Containers[id]; current.Status != "stopped" || current.Desired != "stopped" || current.RunID != "" {
				t.Fatalf("retained source woke: %+v", current)
			}
		}
		waiting := attempt("rollback", "waiting", false)
		if dst.rollbacks != 0 || waiting.Jobs[jobID].Error != offline.Error() {
			t.Fatalf("unexpected offline rollback: %+v", waiting.Jobs[jobID])
		}
		for _, path := range []string{layer, filepath.Join(dstDir, "volumes", v.ID), transfer} {
			_, err := os.Stat(path)
			check(err)
		}
		checkRetained(waiting)
		restart()
		failed := attempt("rollback", "failed", false)
		checkRetained(failed)
		checkCleanup(failed, dstDir)
		restart()
		final := attempt("rollback", "failed", false)
		if final.Jobs[jobID].Error != errMigrationCancelled.Error() || src.purges != 0 || dst.restores != 1 || dst.rollbacks != 1 {
			t.Fatalf("rollback repeated or switched ownership: %+v", final.Jobs[jobID])
		}
		checkRetained(final)
		return
	}
	restart()
	switched := attempt("cleanup", "waiting", true)
	retried, err := os.Stat(layer)
	check(err)
	if !os.SameFile(installed, retried) || dst.restores != 2 || len(dst.receives) != 2 || src.purges != 1 {
		t.Fatal("lost restore acknowledgment duplicated data transfer or installation")
	}
	if err := ledger.Migrate(&switched, switched.Containers[id], switched.Nodes["source"]); err == nil {
		t.Fatal("allowed a return migration before cleanup acknowledgment")
	}
	check(s.sync(ctx, id))
	write("/after", "switched")
	restart()
	done := attempt("", "done", true)
	attempt("", "done", true)
	if src.purges != 2 || dst.restores != 2 || len(src.exports) != 2 || len(dst.receives) != 2 {
		t.Fatal("cleanup replayed migration")
	}
	checkCleanup(done, srcDir, oldLog)
	history, err := os.ReadFile(filepath.Join(dstDir, "containers", id, "startup.log"))
	check(err)
	if string(history) != "previous output" {
		t.Fatalf("startup log changed: %q", history)
	}
	stale := request(c, "sync")
	stale.Instance, stale.Image, stale.Node, stale.Volumes = c, img, initial.Nodes["source"], []spec.Volume{v}
	if _, err := src.Call(ctx, stale, nil); err == nil {
		t.Fatal("stale source binding started after node restart")
	}
	check(s.sync(ctx, id))
	check(s.sync(ctx, id))
	if current := snapshot().Containers[id]; current.Status != "running" || current.RunID == "" || current.RunID == c.RunID {
		t.Fatalf("destination is not running: %+v", current)
	}
	checkSourceData()
	read("/after", "switched")
}
