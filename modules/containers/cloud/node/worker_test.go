package node

import (
	"archive/tar"
	"bytes"
	"crypto/sha256"
	"errors"
	"io/fs"
	"os"
	"testing"
	"time"

	"clara/internal/selected/containers/cloud/spec"
	corefs "clara/pkg/tool/fs"
	"github.com/ClarkQAQ/podkit/oci"
)

func runtimeFixture(t *testing.T) (*Worker, *instance, Request) {
	t.Helper()
	ctx := t.Context()
	w, err := New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(w.Close)
	var b bytes.Buffer
	z := tar.NewWriter(&b)
	if err = z.WriteHeader(&tar.Header{Name: "test", Mode: 0644, Size: 3}); err != nil {
		t.Fatal(err)
	}
	if _, err = z.Write([]byte("one")); err != nil {
		t.Fatal(err)
	}
	if err = z.Close(); err != nil {
		t.Fatal(err)
	}
	img, err := oci.Load(ctx, &b, oci.Options{Home: w.home, Platform: "linux/arm64"})
	if err != nil {
		t.Fatal(err)
	}
	defer img.Close()
	p := spec.Policy{CPUs: 1, MemoryMiB: 128, DiskMiB: 32, Offline: true}
	p.Normalize()
	c := &spec.Container{ID: "job", BindingVersion: 1, Revision: 1, GrantVersion: 1, Grant: "active", Desired: "running", Policy: p}
	q := Request{Op: "sync", ID: c.ID, Instance: c, Binding: 1, Revision: 1, Image: &spec.Image{Platform: img.Platform(), Digest: img.Digest()}, Node: &spec.Node{ID: "node", Disconnect: "grace", GraceSeconds: 900, Reconnect: "previous"}}
	out, err := w.Call(ctx, q, nil)
	if err != nil || out.Instance.Status != "running" {
		t.Fatalf("start: %+v %v", out.Instance, err)
	}
	return w, w.all()[c.ID], q
}
func TestDeadlineAndIdle(t *testing.T) {
	w, i, q := runtimeFixture(t)
	now := time.Now()
	i.mu.Lock()
	i.lastIdle = now.Add(-time.Hour)
	i.busy = 1
	i.check(now)
	if i.vm == nil {
		t.Error("active transfer stopped")
	}
	i.busy = 0
	i.windows["test"] = &window{connected: true}
	i.check(now)
	if i.vm == nil {
		t.Error("terminal stopped")
	}
	delete(i.windows, "test")
	i.lastIdle = now.Add(-30*time.Minute + time.Second)
	i.check(now)
	if i.vm == nil {
		t.Error("early stop")
	}
	i.check(now.Add(time.Second))
	if i.vm != nil || i.c.StopReason != "idle" {
		t.Error("idle did not stop")
	}
	i.mu.Unlock()
	q.Instance.Revision++
	q.Instance.ValidUntil = now.Add(5 * time.Minute).UnixMilli()
	if _, err := w.Call(t.Context(), q, nil); err != nil {
		t.Fatal(err)
	}
	w.Disconnected()
	i.mu.Lock()
	defer i.mu.Unlock()
	i.check(now.Add(4 * time.Minute))
	if i.vm == nil {
		t.Fatal("stopped during grace period")
	}
	i.check(now.Add(5 * time.Minute))
	if i.vm != nil || i.c.StopReason != "expired" {
		t.Fatal("grace overrode grant")
	}
}
func TestRecoveryDoesNotOverrideManualStop(t *testing.T) {
	w, i, q := runtimeFixture(t)
	i.mu.Lock()
	i.node.Disconnect = "immediate"
	i.mu.Unlock()
	w.Disconnected()
	q.Instance.ManualStop = true
	q.Instance.Revision++
	out, err := w.Call(t.Context(), q, nil)
	if err != nil || out.Instance.Status != "stopped" || out.Instance.StopReason != "manual" {
		t.Fatalf("%+v %v", out, err)
	}
	q.Instance.Revision--
	if _, err = w.Call(t.Context(), q, nil); err == nil {
		t.Fatal("accepted stale start")
	}
}
func TestRetireUnderExclusiveLock(t *testing.T) {
	w, i, q := runtimeFixture(t)
	ctx := t.Context()
	d := i.vm.Files
	f, err := d.OpenFile(ctx, "/test", os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	st, err := f.Stat()
	if err != nil {
		t.Fatal(err)
	}
	want := corefs.Removal{Mode: st.Mode(), ModTime: st.ModTime(), Size: 3, Digest: sha256.Sum256([]byte("one"))}
	q.Op = "verify"
	q.Path = "/test"
	q.Manifest = map[string]corefs.Removal{"/test": want}
	if _, err = w.Call(ctx, q, nil); err == nil {
		t.Fatal("retired a live writer")
	}
	if _, err = f.WriteAt([]byte("two"), 0); err != nil {
		t.Fatal(err)
	}
	f.Close()
	if _, err = w.Call(ctx, q, nil); err == nil {
		t.Fatal("retired changed file")
	}
	b, err := d.ReadFile(ctx, q.Path)
	if err != nil || string(b) != "two" {
		t.Fatalf("lost write: %q %v", b, err)
	}
	st, err = d.Stat(ctx, q.Path)
	if err != nil {
		t.Fatal(err)
	}
	want.Digest = sha256.Sum256(b)
	want.ModTime = st.ModTime()
	q.Manifest[q.Path] = want
	if _, err = w.Call(ctx, q, nil); err != nil {
		t.Fatal(err)
	}
	if _, err = d.Stat(ctx, q.Path); !errors.Is(err, fs.ErrNotExist) {
		t.Fatal(err)
	}
}
func TestRetryDelayAndLimit(t *testing.T) {
	for n, seconds := range []int{1, 2, 4, 8, 16, 32, 60, 60, 60} {
		if retryDelay(n) != time.Duration(seconds)*time.Second {
			t.Fatal(n)
		}
	}
	i := &instance{c: spec.Container{Applied: spec.Policy{Exit: "restart", MaxRetries: 2}}}
	for range 2 {
		i.ended(1, nil)
		if i.timeRetry.IsZero() {
			t.Fatal("missing retry")
		}
		i.timeRetry = time.Time{}
	}
	i.ended(1, nil)
	if !i.timeRetry.IsZero() || i.c.Error != "startup_retry_limit" {
		t.Fatal("unexpected retry")
	}
}

func TestExportRejectsFailedFlush(t *testing.T) {
	w, i, q := runtimeFixture(t)
	failure := errors.New("failed to persist writable layer")
	i.mu.Lock()
	i.stop("maintenance")
	i.stopErr = failure
	i.mu.Unlock()
	q.Op, q.Path = "export", "snapshot"
	if _, err := w.Call(t.Context(), q, nil); !errors.Is(err, failure) {
		t.Fatalf("archived unsaved data: %v", err)
	}
	if _, err := os.Stat(w.home.Path("transfer-snapshot")); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("published an incomplete archive: %v", err)
	}
}

func TestDisconnectAndRecoveryPolicies(t *testing.T) {
	for _, disconnect := range []string{"continue", "immediate", "grace"} {
		for _, reconnect := range []string{"policy", "previous", "manual"} {
			for _, mode := range []string{"on_demand", "continuous", "manual_stop"} {
				t.Run(disconnect+"/"+reconnect+"/"+mode, func(t *testing.T) {
					w, i, q := runtimeFixture(t)
					q.Node.Disconnect, q.Node.Reconnect = disconnect, reconnect
					q.Instance.Policy.AlwaysRunning = mode == "continuous"
					q.Instance.ManualStop = mode == "manual_stop"
					if q.Instance.ManualStop {
						q.Instance.Desired = "stopped"
					}
					sync := func() {
						t.Helper()
						q.Instance.Revision++
						out, err := w.Call(t.Context(), q, nil)
						if err != nil {
							t.Fatal(err)
						}
						q.Instance = out.Instance
					}
					sync()
					w.Disconnected()
					i.mu.Lock()
					deadline := i.disconnected.Add(15 * time.Minute)
					i.check(deadline.Add(-time.Millisecond))
					before := i.vm != nil
					i.check(deadline)
					after := i.vm != nil
					i.mu.Unlock()
					if before != (mode != "manual_stop" && disconnect != "immediate") || after != (mode != "manual_stop" && disconnect == "continue") {
						t.Fatalf("disconnect grace: before %v, after %v", before, after)
					}
					sync()
					sync()
					want := mode != "manual_stop" && (reconnect == "previous" || reconnect == "policy" && mode == "continuous")
					if (q.Instance.Status == "running") != want || q.Instance.ManualStop != (mode == "manual_stop" || reconnect == "manual") {
						t.Fatalf("unexpected recovery: %+v", q.Instance)
					}
				})
			}
		}
	}
}
