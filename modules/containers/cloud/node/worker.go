package node

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"clara/internal/selected/containers/cloud/spec"
	"github.com/ClarkQAQ/podkit"
	"github.com/ClarkQAQ/podkit/network"
	"github.com/ClarkQAQ/podkit/oci"
	"github.com/ClarkQAQ/podkit/storage"
	"github.com/samber/do/v2"
)

type Worker struct {
	mu        sync.Mutex
	home      storage.Home
	ctx       context.Context
	cancel    context.CancelFunc
	instances map[string]*instance
}
type instance struct {
	mu                                sync.Mutex
	worker                            *Worker
	c                                 spec.Container
	node                              spec.Node
	image                             spec.Image
	volumes                           []spec.Volume
	vm                                *podkit.VM
	stopErr                           error
	logDone                           <-chan struct{}
	command                           podkit.Command
	busy, views                       int
	lastIdle, disconnected, timeRetry time.Time
	wasRunning                        bool
	lastCPU                           time.Duration
	windows                           map[string]*window
	expire                            *time.Timer
}

// Register creates one worker per process. Its owner closes it after the transport stops.
func Register(i do.Injector, root string) {
	do.Provide(i, func(do.Injector) (*Worker, error) { return New(root) })
}

func New(root string) (*Worker, error) {
	home, err := storage.Home(root).Managed()
	if err != nil {
		return nil, err
	}
	if err = os.MkdirAll(home.Path("logs"), 0700); err != nil {
		return nil, err
	}
	ctx, cancel := context.WithCancel(context.Background())
	w := &Worker{home: home, ctx: ctx, cancel: cancel, instances: map[string]*instance{}}
	go w.watch()
	return w, nil
}
func (w *Worker) all() map[string]*instance {
	w.mu.Lock()
	defer w.mu.Unlock()
	return maps.Clone(w.instances)
}
func (w *Worker) Close() {
	w.cancel()
	for _, i := range w.all() {
		i.mu.Lock()
		if i.expire != nil {
			i.expire.Stop()
		}
		i.stop("shutdown")
		i.mu.Unlock()
	}
}
func (w *Worker) Disconnected() {
	for _, i := range w.all() {
		i.mu.Lock()
		for _, window := range i.windows {
			if window.connected {
				window.connected = false
				i.lastIdle = time.Now()
			}
		}
		if i.disconnected.IsZero() {
			i.disconnected = time.Now()
			i.wasRunning = i.vm != nil
		}
		i.check(time.Now())
		i.mu.Unlock()
	}
}
func (w *Worker) watch() {
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-w.ctx.Done():
			return
		case now := <-ticker.C:
			for _, i := range w.all() {
				if i.mu.TryLock() {
					i.check(now)
					i.mu.Unlock()
				}
			}
		}
	}
}
func (i *instance) expired(now time.Time) bool {
	return i.c.Grant != "active" || i.c.ValidUntil > 0 && now.UnixMilli() >= i.c.ValidUntil
}
func (i *instance) check(now time.Time) {
	if i.vm == nil {
		return
	}
	if i.expired(now) {
		i.stop("expired")
		return
	}
	if !i.disconnected.IsZero() && (i.node.Disconnect == "immediate" || i.node.Disconnect == "grace" && now.Sub(i.disconnected) >= time.Duration(i.node.GraceSeconds)*time.Second) {
		i.stop("disconnect")
		return
	}
	p := i.c.Applied
	if i.busy == 0 && !i.hasTerminal(now) {
		if i.c.RestartAt == "idle" {
			i.stop("resize")
			i.c.Desired = "running"
			return
		}
		if !p.AlwaysRunning && now.Sub(i.lastIdle) >= time.Duration(p.IdleMinutes)*time.Minute {
			i.stop("idle")
			return
		}
	}
	if !i.timeRetry.IsZero() && !now.Before(i.timeRetry) {
		i.timeRetry = time.Time{}
		if p.Restart == "container" {
			retry := i.c.Usage.Retry
			i.stop("retry")
			i.c.Desired = "running"
			desired := i.c.Policy
			i.c.Policy = p
			i.start(retry)
			i.c.Policy = desired
		} else {
			i.launch()
		}
	}
}
func (i *instance) stop(reason string) {
	if i.vm != nil {
		vm := i.vm
		i.vm = nil
		i.stopErr = vm.Close()
		if i.logDone != nil {
			<-i.logDone
			i.logDone = nil
		}
		if i.stopErr != nil {
			i.c.Error = i.stopErr.Error()
		}
	}
	for _, w := range i.windows {
		os.Remove(w.path)
	}
	i.windows = nil
	i.c.RunID = ""
	i.timeRetry = time.Time{}
	i.c.Status = "stopped"
	i.c.Desired = "stopped"
	i.c.StopReason = reason
	i.c.Usage.Tasks = 0
	i.c.Usage.MemoryBytes = 0
	i.c.Usage.CPUPercent = 0
}
func (i *instance) config() (oci.Options, podkit.Config) {
	p := i.c.Applied
	opts := oci.Options{Home: i.worker.home, Name: i.c.ID, Pull: oci.PullNever, Platform: i.image.Platform, PinnedDigest: i.image.Digest}
	if p.Command != "image" {
		opts.Entrypoint = []string{"/bin/sh"}
		opts.ClearCmd = true
	}
	disk := p.DiskMiB << 20
	cfg := podkit.Config{CPUs: p.CPUs, MemoryMiB: int(p.MemoryMiB), ResidentMemoryBytes: p.MemoryMiB << 20, RootFSSizeBytes: &disk}
	if !p.Offline {
		cfg.Network = &network.Config{Mode: network.Direct}
	}
	for _, v := range i.volumes {
		size := v.SizeMiB << 20
		cfg.Volumes = append(cfg.Volumes, podkit.Volume{GuestPath: v.Path, Dir: i.worker.home.Path("volumes/" + v.ID), SizeBytes: &size})
	}
	return opts, cfg
}
func (i *instance) start(retry int) {
	if i.views > 0 || i.expired(time.Now()) || i.c.ManualStop {
		return
	}
	i.c.Applied = i.c.Policy
	opts, cfg := i.config()
	vm, cmd, err := oci.Open(i.worker.ctx, i.image.Digest, opts, cfg)
	if err != nil {
		i.c.Status = "error"
		i.c.Error = err.Error()
		return
	}
	if i.expired(time.Now()) {
		_ = vm.Close()
		i.stop("expired")
		return
	}
	i.vm = vm
	i.stopErr = nil
	i.command = cmd
	i.windows = map[string]*window{}
	i.c.Status = "running"
	i.c.RunID = rand.Text()
	i.c.Error = ""
	i.c.StopReason = ""
	i.c.RestartAt = ""
	i.lastIdle = time.Now()
	i.lastCPU = 0
	i.c.Usage = spec.Usage{Retry: retry, At: i.lastIdle.UnixMilli()}
	i.launch()
}
func (w *Worker) logPath(id string) string { return w.home.Path("containers/" + id + "/startup.log") }
func (i *instance) launch() {
	cmd := i.command
	switch i.c.Applied.Command {
	case "image":
	case "custom":
		cmd.Path = "/bin/sh"
		cmd.Args = []string{"-c", i.c.Applied.Script}
	default:
		return
	}
	log, err := os.OpenFile(i.worker.logPath(i.c.ID), os.O_APPEND|os.O_WRONLY|os.O_CREATE, 0600)
	if err != nil {
		i.ended(-1, err)
		return
	}
	cmd.MergeStderr = true
	proc, err := i.vm.Spawn(i.worker.ctx, cmd)
	if err != nil {
		fmt.Fprintln(log, err)
		log.Close()
		i.ended(-1, err)
		return
	}
	proc.Stdin.Close()
	vm := i.vm
	done := make(chan struct{})
	i.logDone = done
	// The command can exit while an independent child still owns stdout.
	// Report the exit promptly and finish draining before moving the disk.
	go func() {
		_, writeErr := io.Copy(log, proc.Stdout)
		if writeErr != nil {
			_, _ = io.Copy(io.Discard, proc.Stdout)
		}
		exit, _ := proc.Wait()
		_, footerErr := fmt.Fprintf(log, "\n%s exit %d\n", time.Now().UTC().Format(time.RFC3339), exit.ExitCode)
		err := errors.Join(writeErr, footerErr, log.Close())
		close(done)
		if err != nil {
			i.mu.Lock()
			if i.vm == vm {
				i.c.Error = err.Error()
			}
			i.mu.Unlock()
		}
	}()
	go func() {
		exit, err := proc.Wait()
		i.mu.Lock()
		defer i.mu.Unlock()
		if i.vm != vm {
			return
		}
		if i.c.Applied.Exit == "stop" || i.c.Applied.Exit == "restart" && exit.ExitCode != 0 {
			if killErr := proc.KillTree(); killErr == nil {
				i.mu.Unlock()
				<-done
				i.mu.Lock()
				if i.vm != vm {
					return
				}
			} else {
				err = errors.Join(err, killErr)
			}
		}
		i.ended(exit.ExitCode, err)
	}()
}
func (i *instance) ended(code int, err error) {
	i.c.Usage.ExitCode = &code
	if err != nil {
		i.c.Error = err.Error()
	}
	p := i.c.Applied
	switch p.Exit {
	case "stop":
		i.stop("exit")
	case "restart":
		if code == 0 {
			return
		}
		if p.MaxRetries > 0 && i.c.Usage.Retry >= p.MaxRetries {
			i.c.Error = "startup_retry_limit"
			return
		}
		i.timeRetry = time.Now().Add(retryDelay(i.c.Usage.Retry))
		i.c.Usage.Retry++
	}
}
func retryDelay(retry int) time.Duration {
	return time.Duration(min(60, 1<<min(6, retry))) * time.Second
}
func (i *instance) sync(q Request) (Reply, error) {
	i.mu.Lock()
	defer i.mu.Unlock()
	c := *q.Instance
	if c.BindingVersion < i.c.BindingVersion || c.BindingVersion == i.c.BindingVersion && (c.Revision < i.c.Revision || c.GrantVersion < i.c.GrantVersion) {
		return Reply{}, errors.New("stale_container_revision")
	}
	if i.c.ID != "" {
		if c.Revision == i.c.Revision && i.vm == nil && i.c.Desired == "stopped" && c.Desired == "running" && i.c.StopReason != "" {
			c.Desired = "stopped"
			c.StopReason = i.c.StopReason
		}
		if c.BindingVersion == i.c.BindingVersion {
			c.Usage = i.c.Usage
		}
		if i.vm != nil {
			c.RunID = i.c.RunID
			c.Applied = i.c.Applied
			c.Error = i.c.Error
			c.Applied.IdleMinutes = c.Policy.IdleMinutes
			c.Applied.AlwaysRunning = c.Policy.AlwaysRunning
			c.Applied.ReserveCompute = c.Policy.ReserveCompute
			if c.Policy.Command != c.Applied.Command || c.Policy.Script != c.Applied.Script || c.Policy.Offline != c.Applied.Offline {
				c.RestartAt = "immediate"
			}
			c.Applied.Exit = c.Policy.Exit
			c.Applied.Restart = c.Policy.Restart
			c.Applied.MaxRetries = c.Policy.MaxRetries
		}
	}
	i.node = *q.Node
	i.image = *q.Image
	i.volumes = q.Volumes
	if i.c.ID == "" && c.Status == "running" {
		i.wasRunning = true
		i.disconnected = time.Now()
	}
	if !i.disconnected.IsZero() {
		if c.Desired != "stopped" || i.c.StopReason == "disconnect" {
			switch i.node.Reconnect {
			case "manual":
				c.Desired = "stopped"
				c.ManualStop = true
				c.StopReason = "manual"
			case "previous":
				if i.wasRunning {
					c.Desired = "running"
				} else {
					c.Desired = "stopped"
				}
			default:
				if c.Policy.AlwaysRunning {
					c.Desired = "running"
				} else {
					c.Desired = "stopped"
					c.StopReason = "idle"
				}
			}
		}
		i.disconnected = time.Time{}
	}
	if c.ValidUntil != i.c.ValidUntil || i.expire == nil {
		if i.expire != nil {
			i.expire.Stop()
		}
		if c.ValidUntil > 0 {
			i.expire = time.AfterFunc(time.Until(time.UnixMilli(c.ValidUntil)), func() { i.mu.Lock(); defer i.mu.Unlock(); i.check(time.Now()) })
		}
	}
	i.c = c
	if c.Applied.CPUs == 0 {
		i.c.Applied = c.Policy
	}
	switch {
	case i.expired(time.Now()):
		i.stop("expired")
	case c.ManualStop:
		i.stop("manual")
	case c.Wait == "migration":
		i.stop("migration")
		i.c.Desired = c.Desired
	case c.Desired != "running":
		i.stop(c.StopReason)
	case i.vm == nil && c.Status == "running":
		i.c.Status = "stopped"
		i.c.RunID = ""
		i.c.RestartAt = ""
	case c.Wait == "", i.vm != nil:
		if i.vm != nil && c.RestartAt == "immediate" && c.Wait == "" {
			i.stop("resize")
			i.c.Desired = "running"
		}
		if i.vm == nil && c.Wait == "" {
			i.start(0)
		}
	}
	return i.report(), nil
}

func (i *instance) status(q Request) (Reply, error) {
	i.mu.Lock()
	defer i.mu.Unlock()
	if err := i.authorize(q, false); err != nil {
		return Reply{}, err
	}
	return i.report(), nil
}

func (i *instance) report() Reply {
	if i.vm != nil {
		i.c.Status = "running"
		usage := i.vm.Usage()
		now := time.Now().UnixMilli()
		u := &i.c.Usage
		if elapsed := now - u.At; elapsed > 0 {
			u.CPUPercent = float64(usage.CPUTime-i.lastCPU) / float64(time.Duration(elapsed)*time.Millisecond) * 100
			i.lastCPU = usage.CPUTime
			u.At = now
		}
		u.MemoryBytes = usage.MemoryBytes
		u.DiskBytes = usage.RootFSBytes
		u.Tasks = usage.Tasks
		u.Volumes = usage.Volumes
	}
	result := i.c
	return Reply{Instance: &result}
}
func validID(id string) bool {
	return id != "" && id != "." && filepath.IsLocal(id) && !strings.ContainsAny(id, "/\\:")
}
func (w *Worker) Call(ctx context.Context, q Request, src io.Reader) (Reply, error) {
	if err := ctx.Err(); err != nil {
		return Reply{}, err
	}
	if w.ctx.Err() != nil {
		return Reply{}, fs.ErrClosed
	}
	switch q.Op {
	case "hello", "load", "unload", "dropVolume", "restore", "rollback", "offset", "discard", "receive":
		return w.storage(ctx, q, src)
	}
	if !validID(q.ID) {
		return Reply{}, fs.ErrInvalid
	}
	w.mu.Lock()
	i := w.instances[q.ID]
	if i == nil && (q.Op == "sync" || q.Op == "purge" || q.Op == "reimage") {
		r, err := w.receipt(q.ID)
		if err != nil {
			w.mu.Unlock()
			return Reply{}, err
		}
		i = &instance{worker: w, c: spec.Container{BindingVersion: r.Binding}}
		w.instances[q.ID] = i
	}
	w.mu.Unlock()
	if i == nil {
		return Reply{}, fs.ErrNotExist
	}
	switch q.Op {
	case "sync":
		return i.sync(q)
	case "status":
		return i.status(q)
	case "export", "purge", "reimage":
		return i.archive(ctx, q)
	case "logs":
		data, n, err := readChunk(w.logPath(q.ID), q.Offset)
		return Reply{Text: string(data), Next: n}, err
	case "terminal":
		return i.terminal(ctx, *q.Terminal, q)
	case "shell":
		return i.shell(ctx, *q.Shell, q)
	default:
		return i.files(ctx, q, src)
	}
}
