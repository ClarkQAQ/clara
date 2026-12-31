// Package container coordinates account grants, scheduling and Podkit nodes.
package container

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"io/fs"
	"log/slog"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	"clara/internal/apperror"
	"clara/internal/selected/containers/cloud/control"
	"clara/internal/selected/containers/cloud/control/ledger"
	"clara/internal/selected/containers/cloud/node"
	"clara/internal/selected/containers/cloud/spec"
	"clara/internal/selected/storage/cloud"
	store "clara/internal/store/cloud"
	"clara/pkg/util/httputil"
	"github.com/coder/websocket"
	"github.com/samber/do/v2"
)

const builtin = "builtin"

var (
	offline  = apperror.New("container_node_offline", "Container node is offline")
	stopped  = apperror.New("container_manual_stop", "Start the container explicitly")
	readOnly = apperror.New("container_read_only", "Container is read-only")
	busy     = apperror.New("container_busy", "Container operation is in progress")
)

type Service struct {
	db       *store.Store
	ctl      *control.Service
	blobs    *blob.Store
	dir      string
	local    *node.Worker
	ctx      context.Context
	cancel   context.CancelFunc
	mu       sync.Mutex
	clients  map[string]node.Client
	locks    sync.Map
	observed sync.Map
	samples  sync.Map
	waits    map[string]*wake
	kick     chan struct{}
	group    sync.WaitGroup
}

func New(ctx context.Context, db *store.Store, blobs *blob.Store, dir string) (*Service, error) {
	i := do.New()
	do.ProvideValue(i, db)
	do.ProvideValue(i, blobs)
	Register(ctx, i, dir)
	return do.Invoke[*Service](i)
}

// Register binds the Cloud controller and its built-in worker to the same scope.
func Register(ctx context.Context, i do.Injector, dir string) {
	node.Register(i, filepath.Join(dir, builtin))
	do.Provide(i, func(i do.Injector) (*control.Service, error) { return control.New(do.MustInvoke[*store.Store](i)), nil })
	do.Provide(i, func(i do.Injector) (*Service, error) {
		db, blobs := do.MustInvoke[*store.Store](i), do.MustInvoke[*blob.Store](i)
		ctl := do.MustInvoke[*control.Service](i)
		local, err := do.Invoke[*node.Worker](i)
		if err != nil {
			return nil, err
		}
		s := &Service{
			db: db, ctl: ctl, blobs: blobs, dir: dir, local: local,
			clients: map[string]node.Client{builtin: local},
			kick:    make(chan struct{}, 1), waits: map[string]*wake{},
		}
		if err := s.start(ctx); err != nil {
			s.Close()
			return nil, err
		}
		return s, nil
	})
}

func (s *Service) start(ctx context.Context) error {
	s.ctx, s.cancel = context.WithCancel(ctx)
	err := s.ctl.Apply(s.ctx, func(st *spec.State) error {
		for key := range st.Holds {
			if strings.HasPrefix(key, "image:") {
				delete(st.Holds, key)
			}
		}
		for _, c := range st.Containers {
			cancelWake(st, c)
		}
		for _, n := range st.Nodes {
			n.Online = false
		}
		if st.Nodes[builtin] == nil {
			st.Nodes[builtin] = &spec.Node{ID: builtin, Name: "Built-in", CPUs: runtime.NumCPU(), MemoryMiB: 4096, DiskMiB: 102400, Disconnect: "continue", Reconnect: "policy"}
		}
		return nil
	})
	if err != nil {
		return err
	}
	if err := s.online(s.ctx, builtin, s.local); err != nil {
		return err
	}
	s.group.Go(s.run)
	return nil
}

func (s *Service) Close() {
	s.cancel()
	s.group.Wait()
	s.local.Close()
}
func (s *Service) lock(id string) *sync.Mutex {
	v, _ := s.locks.LoadOrStore(id, &sync.Mutex{})
	return v.(*sync.Mutex)
}
func (s *Service) signal() {
	select {
	case s.kick <- struct{}{}:
	default:
	}
}
func (s *Service) client(id string) node.Client {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.clients[id]
}
func (s *Service) change(ctx context.Context, fn func(*spec.State) error) error {
	return s.ctl.Apply(ctx, func(st *spec.State) error {
		if err := fn(st); err != nil {
			return err
		}
		ledger.Schedule(st, time.Now().UnixMilli())
		return nil
	})
}
func (s *Service) online(ctx context.Context, id string, client node.Client) error {
	out, err := client.Call(ctx, node.Request{Op: "hello"}, nil)
	if err != nil {
		return err
	}
	return s.change(ctx, func(st *spec.State) error {
		n := st.Nodes[id]
		if n == nil {
			return fs.ErrNotExist
		}
		n.Online = true
		n.LastSeenAt = time.Now().UnixMilli()
		n.ImageIDs = nil
		n.Platforms = []string{"linux/arm64", "linux/amd64"}
		for _, image := range st.Images {
			if slices.Contains(out.Images, image.Digest) {
				n.ImageIDs = append(n.ImageIDs, image.ID)
			}
		}
		slices.Sort(n.ImageIDs)
		return nil
	})
}
func tokenHash(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

type remoteClient struct {
	node.Client
	probe httputil.IdleProbe
}

func (c *remoteClient) Call(ctx context.Context, q node.Request, src io.Reader) (node.Reply, error) {
	if !c.probe.Begin() {
		return node.Reply{}, offline
	}
	out, err := c.Client.Call(ctx, q, src)
	if out.Body == nil {
		c.probe.End()
	} else {
		out.Body = remoteStream{out.Body, sync.OnceFunc(c.probe.End)}
	}
	return out, err
}

type remoteStream struct {
	io.ReadCloser
	end func()
}

func (s remoteStream) Close() error {
	defer s.end()
	return s.ReadCloser.Close()
}

func (s *Service) Connect(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithCancel(s.ctx)
	defer cancel()
	id := r.Header.Get("Clara-Node")
	token, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	st, err := s.ctl.Snapshot(ctx)
	n := st.Nodes[id]
	if err != nil || !ok || n == nil || id == builtin || r.Header.Get("Clara-Protocol") != "1" || n.TokenHash != tokenHash(token) {
		http.Error(w, "invalid_node", http.StatusForbidden)
		return
	}
	ws, err := websocket.Accept(w, r, nil)
	if err != nil {
		return
	}
	defer ws.CloseNow()
	conn := websocket.NetConn(ctx, ws, websocket.MessageBinary)
	h2, err := httputil.ReverseHTTP2Client(ctx, conn, "clara-node:80", nil)
	if err != nil {
		return
	}
	defer h2.Close()
	client := &remoteClient{Client: node.Remote{Conn: h2}}
	s.mu.Lock()
	if s.clients[id] != nil {
		s.mu.Unlock()
		return
	}
	s.clients[id] = client
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		delete(s.clients, id)
		s.mu.Unlock()
		_ = s.change(ctx, func(st *spec.State) error {
			if n := st.Nodes[id]; n != nil && s.client(id) == nil {
				n.Online = false
			}
			return nil
		})
		s.signal()
	}()
	probe, stop := context.WithTimeout(ctx, s.blobs.Limits().HTTPTimeout)
	err = s.online(probe, id, client)
	stop()
	if err != nil {
		return
	}
	s.signal()
	// Only Cloud probes the link. HTTP/2 copies its ping timeout at startup
	// and cannot follow changes to the runtime budget on this shared connection.
	ping := time.NewTicker(15 * time.Second)
	defer ping.Stop()
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ping.C:
			if !client.probe.Healthy(ctx, s.blobs.Limits().HTTPTimeout, nil, ws.Ping) {
				return
			}
		case <-tick.C:
			if h2.Err() != nil {
				return
			}
		}
	}
}
func (s *Service) run() {
	tick := time.NewTicker(2 * time.Second)
	defer tick.Stop()
	var last time.Time
	for {
		select {
		case <-s.ctx.Done():
			return
		case <-s.kick:
		case <-tick.C:
		}
		if time.Since(last) >= 2*time.Second {
			if err := s.ctl.Reconcile(s.ctx); err != nil {
				slog.Error("container grants", "error", err)
			}
			last = time.Now()
		}
		if err := s.cycle(s.ctx); err != nil && s.ctx.Err() == nil {
			slog.Error("container reconciliation", "error", err)
		}
	}
}
func (s *Service) cycle(ctx context.Context) error {
	now := time.Now().UnixMilli()
	if err := s.change(ctx, func(st *spec.State) error {
		s.mergeUsage(st)
		for _, n := range st.Nodes {
			if n.Online && now-n.LastSeenAt >= 15000 {
				n.LastSeenAt = now
			}
		}
		for _, c := range st.Containers {
			if pending(st, c.ID) != nil {
				continue
			}
			if c.TargetNodeID != "" {
				newJob(st, "migrate", c, "")
			}
			if c.Grant == "deleting" {
				newJob(st, "delete", c, "")
			}
		}
		return nil
	}); err != nil {
		return err
	}
	st, err := s.ctl.Snapshot(ctx)
	if err != nil {
		return err
	}
	for _, a := range st.Artifacts {
		if a.ExpiresAt > 0 && a.ExpiresAt <= now {
			_ = s.removeObject(ctx, a.ID, false)
		}
	}
	for _, j := range st.Jobs {
		if j.State == "pending" || j.State == "running" || j.State == "waiting" {
			lock := s.lock("job-" + j.ID)
			if !lock.TryLock() {
				continue
			}
			s.group.Go(func() { defer lock.Unlock(); s.process(ctx, j.ID) })
		}
	}
	for _, c := range st.Containers {
		if c.NodeID == "" || s.client(c.NodeID) == nil || pending(&st, c.ID) != nil || c.Status == "stopped" && c.Desired == "stopped" && s.synced(&st, c) {
			continue
		}
		lock := s.lock(c.ID)
		if !lock.TryLock() {
			continue
		}
		s.group.Go(func() {
			defer lock.Unlock()
			if c.Status == "running" && c.Desired == "running" && c.Wait == "" && c.RestartAt != "immediate" && s.sample(ctx, &st, c) {
				return
			}
			if err := s.sync(ctx, c.ID); err != nil && ctx.Err() == nil {
				_ = s.ctl.Apply(ctx, func(state *spec.State) error {
					if current := state.Containers[c.ID]; current != nil && current.Revision == c.Revision {
						current.Error = err.Error()
					}
					return nil
				})
			}
		})
	}
	return nil
}

// Steady-state polls never reapply a policy or dispatch a start. Batch their
// counters into the next scheduling transaction. Reconcile transitions now.
type usageSample struct {
	version observation
	run     string
	usage   spec.Usage
}

func (s *Service) sample(ctx context.Context, st *spec.State, c *spec.Container) bool {
	client := s.client(c.NodeID)
	if client == nil {
		return false
	}
	version := s.observedVersion(st, c, client)
	if v, ok := s.observed.Load(c.ID); !ok || v != version {
		return false
	}
	out, err := client.Call(ctx, request(c, "status"), nil)
	r := out.Instance
	if err != nil || r == nil || r.RunID != c.RunID || r.Status != c.Status || r.Desired != c.Desired || r.Error != c.Error {
		return false
	}
	s.samples.Store(c.ID, usageSample{version, r.RunID, r.Usage})
	return true
}

func (s *Service) mergeUsage(st *spec.State) {
	s.samples.Range(func(key, _ any) bool {
		value, ok := s.samples.LoadAndDelete(key)
		if !ok {
			return true
		}
		r := value.(usageSample)
		c := st.Containers[key.(string)]
		if c != nil && c.RunID == r.run && c.Status == "running" && r.usage.At >= c.Usage.At && r.version == s.observedVersion(st, c, s.client(c.NodeID)) {
			c.Usage = r.usage
		}
		return true
	})
}

func attached(st *spec.State, id string) []spec.Volume {
	var vols []spec.Volume
	for _, k := range slices.Sorted(maps.Keys(st.Volumes)) {
		v := st.Volumes[k]
		if v.ContainerID == id {
			vols = append(vols, *v)
		}
	}
	return vols
}
func request(c *spec.Container, op string) node.Request {
	return node.Request{ID: c.ID, Op: op, Binding: c.BindingVersion, Revision: c.Revision}
}

type observation struct {
	client                   node.Client
	revision, binding, grant int64
	disconnect, reconnect    string
	grace                    int64
}

func (s *Service) observedVersion(st *spec.State, c *spec.Container, client node.Client) observation {
	n := st.Nodes[c.NodeID]
	if n == nil {
		return observation{}
	}
	return observation{client, c.Revision, c.BindingVersion, c.GrantVersion, n.Disconnect, n.Reconnect, n.GraceSeconds}
}
func (s *Service) synced(st *spec.State, c *spec.Container) bool {
	v, ok := s.observed.Load(c.ID)
	return ok && v == s.observedVersion(st, c, s.client(c.NodeID))
}
func (s *Service) sync(ctx context.Context, id string) error {
	st, err := s.ctl.Snapshot(ctx)
	if err != nil {
		return err
	}
	c := st.Containers[id]
	if c == nil {
		return fs.ErrNotExist
	}
	if pending(&st, id) != nil {
		return busy
	}
	return s.syncInstance(ctx, &st, c)
}
func (s *Service) syncInstance(ctx context.Context, st *spec.State, c *spec.Container) error {
	n := st.Nodes[c.NodeID]
	client := s.client(c.NodeID)
	img := st.Images[c.ImageID]
	if n == nil || client == nil || !n.Online {
		return offline
	}
	if img == nil {
		return errors.New("container_image_missing")
	}
	if !slices.Contains(n.ImageIDs, img.ID) {
		if err := s.distribute(ctx, n.ID, img); err != nil {
			return err
		}
	}
	if c.WakeID != "" && c.Wait == "" {
		if err := s.claimWake(ctx, c); err != nil {
			return err
		}
	}
	q := request(c, "sync")
	q.Node = n
	q.Image = img
	q.Instance = c
	q.Volumes = attached(st, c.ID)
	out, err := client.Call(ctx, q, nil)
	if err != nil {
		return err
	}
	r := out.Instance
	if r == nil {
		return fs.ErrInvalid
	}
	err = s.change(ctx, func(state *spec.State) error {
		cur := state.Containers[c.ID]
		if cur == nil || cur.Revision != c.Revision || cur.BindingVersion != c.BindingVersion || cur.GrantVersion != c.GrantVersion || s.client(c.NodeID) != client {
			return nil
		}
		if r.Status == "running" || r.Status == "stopped" {
			for _, v := range state.Volumes {
				if v.DetachingFrom == c.ID {
					v.DetachingFrom = ""
				}
			}
		}
		cur.Status, cur.RunID, cur.Error, cur.Usage = r.Status, r.RunID, r.Error, r.Usage
		cur.Applied, cur.RestartAt = r.Applied, r.RestartAt
		cur.Desired, cur.StopReason, cur.ManualStop = r.Desired, r.StopReason, r.ManualStop
		return nil
	})
	if err == nil {
		s.observed.Store(c.ID, s.observedVersion(st, c, client))
	}
	return err
}
func randomID() string                     { return strings.ToLower(rand.Text()) }
func (s *Service) temp() (*os.File, error) { return os.CreateTemp(s.dir, ".artifact-*") }
