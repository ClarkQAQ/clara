package container

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"io/fs"
	"math"
	"path"
	"slices"
	"strings"
	"time"

	"clara/internal/billing"
	"clara/internal/container/control"
	"clara/internal/container/control/ledger"
	"clara/internal/container/node"
	"clara/internal/container/spec"
	corefs "clara/pkg/tool/fs"
	"clara/pkg/tool/terminal"
)

type actionInput struct {
	NodeID, PoolID, ImageID, Name, Platform, Path, To string
	Priority                                          int
	Op, Window, Input, Text, Cwd                      string
	Cols, Rows                                        int
	Offset                                            int64
}

func (s *Service) Owner(ctx context.Context, actor string, admin bool, id string) (string, error) {
	if !admin {
		return actor, nil
	}
	st, err := s.ctl.Snapshot(ctx)
	if err != nil {
		return "", err
	}
	c := st.Containers[id]
	if c == nil {
		return "", fs.ErrNotExist
	}
	return c.AccountID, nil
}
func (s *Service) list(ctx context.Context, owner string, admin bool) (spec.State, error) {
	st, err := s.ctl.Snapshot(ctx)
	if err != nil {
		return st, err
	}
	st.Holds = nil
	for _, n := range st.Nodes {
		n.TokenHash = ""
		if n.ImageIDs == nil {
			n.ImageIDs = []string{}
		}
	}
	if admin {
		return st, nil
	}
	result := spec.NewState()
	delete(result.Pools, spec.DefaultPoolID)
	for _, c := range st.Containers {
		if c.AccountID != owner {
			continue
		}
		c.Policy.Script = ""
		c.Applied.Script = ""
		c.Allocation = spec.Hold{}
		result.Containers[c.ID] = c
	}
	return result, nil
}
func (s *Service) Action(ctx context.Context, actor string, admin bool, op, id, raw string) (any, error) {
	if raw == "" {
		raw = "{}"
	}
	var in actionInput
	if err := json.Unmarshal([]byte(raw), &in); err != nil {
		return nil, fs.ErrInvalid
	}
	if op == "list" {
		return s.list(ctx, actor, admin)
	}
	switch op {
	case "files", "rename", "remove", "mkdir", "terminal", "logs":
		owner, err := s.Owner(ctx, actor, admin, id)
		if err != nil {
			return nil, err
		}
		return s.workspaceAction(ctx, owner, id, op, in)
	case "start", "stop", "restart", "preferences":
	default:
		if !admin {
			return nil, fs.ErrPermission
		}
	}
	switch op {
	case "removePool":
		return nil, s.ctl.ApplyCatalog(ctx, func(st *spec.State, settings billing.Settings) error {
			if settings.UsesContainerPool(id) {
				return busy
			}

			if id == spec.DefaultPoolID {
				return fs.ErrPermission
			}
			for _, n := range st.Nodes {
				if slices.Contains(n.PoolIDs, id) {
					return busy
				}
			}
			for _, c := range st.Containers {
				if slices.Contains(c.Policy.PoolIDs, id) {
					return busy
				}
			}
			delete(st.Pools, id)
			return nil
		})
	case "removeImage", "removeArtifact":
		return nil, s.removeObject(ctx, id, op == "removeImage")
	case "pull":
		return s.Load(ctx, "pull", in.Name, in.Platform, nil)
	case "distribute":
		st, err := s.ctl.Snapshot(ctx)
		if err != nil {
			return nil, err
		}
		img := st.Images[id]
		if img == nil {
			return nil, fs.ErrNotExist
		}
		matched := false
		for _, n := range st.Nodes {
			if n.ID == in.NodeID || slices.Contains(n.PoolIDs, in.PoolID) {
				matched = true
				if err := s.distribute(ctx, n.ID, img); err != nil {
					return nil, err
				}
			}
		}
		if !matched {
			return nil, fs.ErrNotExist
		}
		return nil, nil
	case "create", "update", "import":
		c := spec.Container{RetentionDays: 7}
		if json.Unmarshal([]byte(raw), &c) != nil || c.AccountID == "" || strings.TrimSpace(c.Name) == "" || c.ValidUntil < 0 || c.RetentionDays < 0 {
			return nil, fs.ErrInvalid
		}
		if _, err := s.db.Account.Get(ctx, c.AccountID); err != nil {
			return nil, err
		}
		if op == "import" {
			return s.importContainer(ctx, id, c)
		}
		return s.assign(ctx, id, c, op == "update")
	case "removeVolume":
		return nil, s.removeVolume(ctx, id)
	}
	var result any
	err := s.change(ctx, func(st *spec.State) error {
		switch op {
		case "settings":
			cfg := st.Settings
			if json.Unmarshal([]byte(raw), &cfg) != nil || cfg.DefaultImageID != "" && st.Images[cfg.DefaultImageID] == nil || cfg.BackupDays < 0 || cfg.ExportHours < 0 || cfg.RetentionDays < 0 {
				return fs.ErrInvalid
			}
			st.Settings = cfg
			return nil
		case "pool":
			if strings.TrimSpace(in.Name) == "" {
				return fs.ErrInvalid
			}
			if id == "" {
				id = randomID()
			} else if st.Pools[id] == nil {
				return fs.ErrNotExist
			}
			st.Pools[id] = &spec.Pool{ID: id, Name: in.Name}
			result = st.Pools[id]
			return nil
		case "node":
			var n spec.Node
			if json.Unmarshal([]byte(raw), &n) != nil {
				return fs.ErrInvalid
			}
			if n.Name == "" || n.CPUs < 0 || n.MemoryMiB < 0 || n.DiskMiB < 0 || n.GraceSeconds < 0 || n.GraceSeconds > math.MaxInt64/int64(time.Second) {
				return fs.ErrInvalid
			}
			if n.Disconnect == "" {
				n.Disconnect = "continue"
			}
			if n.Reconnect == "" {
				n.Reconnect = "policy"
			}
			if !slices.Contains([]string{"continue", "immediate", "grace"}, n.Disconnect) || !slices.Contains([]string{"policy", "previous", "manual"}, n.Reconnect) {
				return fs.ErrInvalid
			}
			if len(n.PoolIDs) == 0 {
				n.PoolIDs = []string{spec.DefaultPoolID}
			}
			for _, pool := range n.PoolIDs {
				if st.Pools[pool] == nil {
					return fs.ErrInvalid
				}
			}
			if id == "" {
				id = randomID()
				token := rand.Text()
				n.TokenHash = tokenHash(token)
				n.LastSeenAt = 0
				n.Online = false
				n.ImageIDs = nil
				n.Platforms = nil
				result = map[string]string{"id": id, "token": token}
			} else {
				existing := st.Nodes[id]
				if existing == nil {
					return fs.ErrNotExist
				}
				n.TokenHash = existing.TokenHash
				n.Online = existing.Online
				n.LastSeenAt = existing.LastSeenAt
				n.ImageIDs = existing.ImageIDs
				n.Platforms = existing.Platforms
			}
			n.ID = id
			st.Nodes[id] = &n
			return nil
		case "removeNode":
			if id == builtin || s.client(id) != nil {
				return busy
			}
			for _, c := range st.Containers {
				if c.NodeID == id || c.TargetNodeID == id || c.Policy.NodeID == id {
					return busy
				}
			}
			for _, v := range st.Volumes {
				if v.NodeID == id {
					return busy
				}
			}
			for _, holds := range st.Holds {
				for _, h := range holds {
					if h.NodeID == id {
						return busy
					}
				}
			}
			for _, j := range st.Jobs {
				if (j.NodeID == id || j.Destination == id) && j.State != "failed" && j.State != "done" {
					return busy
				}
			}
			delete(st.Nodes, id)
			return nil
		case "volume":
			var v spec.Volume
			if json.Unmarshal([]byte(raw), &v) != nil {
				return fs.ErrInvalid
			}
			v.DetachingFrom = ""
			return volume(st, id, v)
		}
		c := st.Containers[id]
		if c == nil || !admin && c.AccountID != actor {
			return fs.ErrNotExist
		}
		if pending(st, id) != nil || c.Grant == "deleting" {
			return busy
		}
		switch op {
		case "preferences":
			if strings.TrimSpace(in.Name) == "" {
				return fs.ErrInvalid
			}
			c.Name = in.Name
			c.Priority = in.Priority
		case "start", "stop", "restart":
			if c.Grant != "active" || c.ValidUntil > 0 && time.Now().UnixMilli() >= c.ValidUntil {
				return readOnly
			}
			c.WakeID = ""
			c.ManualStop = op == "stop"
			c.Error = ""
			if c.ManualStop {
				c.Desired = "stopped"
				c.StopReason = "manual"
			} else {
				c.Desired = "running"
				c.StopReason = ""
				if op == "restart" {
					c.RestartAt = "immediate"
				}
			}
		case "migrate":
			return control.Migrate(st, c, st.Nodes[in.NodeID])
		case "delete", "export", "reimage":
			if op == "reimage" && (c.Grant != "active" || st.Images[in.ImageID] == nil) {
				return fs.ErrInvalid
			}
			if op == "delete" {
				c.Grant = "deleting"
				c.GrantVersion++
				c.Desired = "stopped"
				if c.NodeID == "" {
					delete(st.Containers, id)
					return nil
				}
			}
			if c.NodeID == "" {
				return offline
			}
			result = newJob(st, op, c, in.ImageID)
		default:
			return fs.ErrInvalid
		}
		c.Revision++
		return nil
	})
	if err == nil {
		s.signal()
	}
	return result, err
}
func (s *Service) assign(ctx context.Context, id string, in spec.Container, update bool) (any, error) {
	in.Policy.Normalize()
	if err := in.Policy.Valid(); err != nil {
		return nil, err
	}
	now := time.Now().UnixMilli()
	if !update {
		id = randomID()
	}
	err := s.change(ctx, func(st *spec.State) error {
		if in.Policy.NodeID != "" && st.Nodes[in.Policy.NodeID] == nil || in.Policy.ImageID != "" && st.Images[in.Policy.ImageID] == nil {
			return fs.ErrInvalid
		}
		for _, p := range in.Policy.PoolIDs {
			if st.Pools[p] == nil {
				return fs.ErrInvalid
			}
		}
		var c *spec.Container
		if update {
			c = st.Containers[id]
			if c == nil || c.Source != "manual" || c.AccountID != in.AccountID {
				return fs.ErrInvalid
			}
			if pending(st, id) != nil || c.Grant == "deleting" || c.Grant == "retained" && c.RetainUntil <= now || in.Revision != 0 && in.Revision != c.Revision {
				return busy
			}
			in.Policy.ImageID = c.Policy.ImageID
			if err := control.Resize(c, in.Policy); err != nil {
				return err
			}
		} else {
			if in.ValidUntil > 0 && in.ValidUntil <= now {
				return fs.ErrInvalid
			}
			c = &spec.Container{ID: id, AccountID: in.AccountID, CreatedAt: now, Source: "manual", Grant: "active", Policy: in.Policy, Status: "pending", Desired: "stopped"}
			if in.Policy.Start == "immediate" || in.Policy.AlwaysRunning {
				c.Desired = "running"
			}
			st.Containers[id] = c
		}
		c.Name = in.Name
		c.ValidUntil = in.ValidUntil
		c.RetentionDays = in.RetentionDays
		c.Revision++
		c.GrantVersion++
		ledger.SyncManual(st, c, now)
		control.Schedule(st, now)
		if !update && c.Policy.Admission == "strict" && c.Wait != "" {
			return ledger.ErrCapacity
		}
		return nil
	})
	if err == nil {
		s.signal()
	}
	return map[string]string{"id": id}, err
}
func volume(st *spec.State, id string, v spec.Volume) error {
	if v.Name == "" || v.SizeMiB <= 0 || v.SizeMiB > math.MaxInt64>>20 {
		return fs.ErrInvalid
	}
	old := st.Volumes[id]
	delta := v.SizeMiB
	if id != "" {
		if old == nil || old.NodeID != v.NodeID || v.SizeMiB < old.SizeMiB {
			return fs.ErrInvalid
		}
		if old.DetachingFrom != "" {
			return busy
		}
		if old.ContainerID != "" && old.ContainerID != v.ContainerID {
			if c := st.Containers[old.ContainerID]; c != nil {
				if v.ContainerID != "" && (c.Status == "running" || c.Desired == "running") {
					return busy
				}
				if v.ContainerID == "" {
					v.DetachingFrom = old.ContainerID
				}
			}
		}
		delta -= old.SizeMiB
	} else {
		id = randomID()
	}
	if delta > 0 && !control.Fits(st, st.Nodes[v.NodeID], 0, 0, delta) {
		return ledger.ErrCapacity
	}
	if v.ContainerID != "" {
		c := st.Containers[v.ContainerID]
		if c == nil || c.NodeID != v.NodeID || c.Grant != "active" || !path.IsAbs(v.Path) || path.Clean(v.Path) != v.Path || v.Path == "/" {
			return fs.ErrInvalid
		}
		for _, other := range attached(st, c.ID) {
			if other.ID != id && other.Path == v.Path {
				return fs.ErrExist
			}
		}
	} else {
		v.Path = ""
	}
	for _, vol := range []*spec.Volume{old, &v} {
		if vol == nil || vol.ContainerID == "" {
			continue
		}
		c := st.Containers[vol.ContainerID]
		if c == nil || pending(st, c.ID) != nil || c.Grant == "deleting" || !st.Nodes[c.NodeID].Online {
			return busy
		}
		if c.Status == "running" {
			c.RestartAt = "immediate"
		}
		c.Revision++
	}
	v.ID = id
	st.Volumes[id] = &v
	return nil
}
func (s *Service) removeVolume(ctx context.Context, id string) error {
	st, err := s.ctl.Snapshot(ctx)
	if err != nil {
		return err
	}
	v := st.Volumes[id]
	if v == nil {
		return fs.ErrNotExist
	}
	if v.ContainerID != "" || v.DetachingFrom != "" {
		return busy
	}
	client := s.client(v.NodeID)
	if client == nil {
		return offline
	}
	err = s.change(ctx, func(st *spec.State) error {
		if st.Volumes[id] == nil || *st.Volumes[id] != *v {
			return busy
		}
		delete(st.Volumes, id)
		return nil
	})
	if err != nil {
		return err
	}
	_, err = client.Call(ctx, node.Request{Op: "dropVolume", ID: id}, nil)
	if err != nil {
		_ = s.ctl.Apply(context.WithoutCancel(ctx), func(st *spec.State) error { st.Volumes[id] = v; return nil })
	}
	return err
}
func (s *Service) workspaceAction(ctx context.Context, owner, id, op string, in actionInput) (any, error) {
	f := files{s, owner, id}
	p, err := corefs.Clean(in.Path)
	if err != nil {
		return nil, err
	}
	switch op {
	case "files":
		entries, err := f.ReadDir(ctx, p)
		if err != nil {
			return nil, err
		}
		out := make([]any, 0, len(entries))
		for _, e := range entries {
			out = append(out, map[string]any{"name": e.Name, "size": e.Size, "dir": e.IsDir, "modified": e.ModTime.UnixMilli()})
		}
		return map[string]any{"entries": out}, nil
	case "mkdir":
		return nil, f.Mkdir(ctx, p, 0755)
	case "remove":
		return nil, f.Remove(ctx, p, corefs.RemoveOptions{Recursive: true})
	case "rename":
		to, err := corefs.Clean(in.To)
		if err != nil {
			return nil, err
		}
		return nil, f.Rename(ctx, p, to)
	case "logs":
		out, err := s.call(ctx, owner, id, false, node.Request{Op: "logs", Offset: in.Offset}, nil)
		return map[string]any{"text": out.Text, "next": out.Next}, err
	case "terminal":
		if in.Op == "open" {
			in.Window = randomID()
		}
		if in.Input == "" {
			in.Input = in.Text
		}
		f, err := s.Terminal(ctx, owner, id, terminal.Request{ID: in.Window, Op: in.Op, Cwd: in.Cwd, Cols: in.Cols, Rows: in.Rows, Offset: in.Offset, Input: in.Input})
		return map[string]any{"window": in.Window, "output": string(f.Output), "next": in.Offset + int64(len(f.Output)), "closed": !f.Running}, err
	}
	return nil, fs.ErrInvalid
}
