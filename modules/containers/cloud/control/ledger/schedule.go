package ledger

import (
	"slices"

	"clara/internal/apperror"
	"clara/internal/selected/containers/cloud/spec"
)

var ErrCapacity = apperror.New("container_capacity_insufficient", "Insufficient container capacity")

func imageID(s *spec.State, c *spec.Container, p spec.Policy) string {
	if c != nil && c.ImageID != "" {
		return c.ImageID
	}
	if p.ImageID != "" {
		return p.ImageID
	}
	return s.Settings.DefaultImageID
}

func bind(c *spec.Container, h spec.Hold) {
	c.ImageID, c.NodeID = h.ImageID, h.NodeID
	if c.Source == "manual" {
		c.Policy.NodeID = h.NodeID
		c.Policy.NodeIDs = nil
		c.Policy.AutoMigrate = false
	}
	c.Applied = c.Policy.Clone()
	c.Allocation = h
	c.BindingVersion++
}

// Plan checks the entire purchase without creating instances. Existing slots
// only consume the additional capacity needed for this transaction.
func Plan(s *spec.State, account string, p spec.Policy, now int64) ([]spec.Hold, error) {
	p.Normalize()
	b := budget(s)
	slots := ownerSlots(s, account, now)
	var holds []spec.Hold
	for i := 0; i < p.Count; i++ {
		var c *spec.Container
		if i < len(slots) {
			c = slots[i]
		}
		h := resources(p)
		h.ImageID = imageID(s, c, p)
		if s.Images[h.ImageID] == nil {
			return nil, ErrCapacity
		}
		if c == nil || c.NodeID == "" {
			var ok bool
			h, ok = b.place(p, h, nil)
			if !ok {
				return nil, ErrCapacity
			}
		} else if c.TargetNodeID != "" {
			if p.NodeChange != "keep" && !slices.Contains(targets(p), c.TargetNodeID) {
				return nil, ErrCapacity
			}
			h = difference(b.transfer(c, c.TargetNodeID, p), b.transfer(c, c.TargetNodeID, c.Policy))
			if !b.fits(h) {
				return nil, ErrCapacity
			}
		} else if p.NodeChange != "keep" && !slices.Contains(targets(p), c.NodeID) {
			var ok bool
			h, ok = b.place(p, b.transfer(c, "", p), c)
			if !ok {
				return nil, ErrCapacity
			}
		} else if c.Grant == "active" && (c.ValidUntil == 0 || c.ValidUntil > now) && c.Policy.CPUs >= p.CPUs && c.Policy.MemoryMiB >= p.MemoryMiB && c.Policy.DiskMiB >= p.DiskMiB {
			h = spec.Hold{}
		} else {
			h.NodeID = c.NodeID
			h = difference(h, used(c))
			if !b.fits(h) {
				return nil, ErrCapacity
			}
		}
		b.use(h)
		holds = append(holds, h)
	}
	return holds, nil
}

func Migrate(s *spec.State, c *spec.Container, n *spec.Node) error {
	if n == nil || c.NodeID == "" || c.NodeID == n.ID || c.TargetNodeID != "" || c.Grant != "active" {
		return apperror.New("container_invalid_target", "Invalid container migration target")
	}
	b := budget(s)
	if b.cleanup[c.ID][n.ID] || !b.fits(b.transfer(c, n.ID, c.Policy)) {
		return ErrCapacity
	}
	c.TargetNodeID = n.ID
	c.Wait = "migration"
	c.Revision++
	return nil
}

func Schedule(s *spec.State, now int64) {
	var pending []*spec.Container
	for _, c := range s.Containers {
		if c.Grant != "active" {
			continue
		}
		if c.ValidUntil > 0 && c.ValidUntil <= now {
			if c.Source == "manual" {
				expire(s, c, now)
			}
			continue
		}
		pending = append(pending, c)
	}
	slices.SortFunc(pending, earlier)
	b := budget(s)
	for _, c := range pending {
		oldWait, oldTarget, oldNode, oldDesired := c.Wait, c.TargetNodeID, c.NodeID, c.Desired
		c.Policy.Normalize()
		if c.ManualStop || c.Policy.AlwaysRunning {
			c.WakeID = ""
		}
		if c.ManualStop {
			c.Desired = "stopped"
			c.StopReason = "manual"
		} else if c.Policy.AlwaysRunning && c.StopReason != "disconnect" && c.StopReason != "exit" {
			c.Desired = "running"
		}
		c.Wait = b.schedule(c)
		if oldWait != c.Wait || oldTarget != c.TargetNodeID || oldNode != c.NodeID || oldDesired != c.Desired {
			c.Revision++
		}
	}
}

func migrationDue(c *spec.Container) bool {
	return c.Policy.NodeChange == "immediate" || c.Policy.NodeChange == "next_start" && c.Desired == "running" && (!live(c) || c.RestartAt == "immediate")
}

func (b *capacity) schedule(c *spec.Container) string {
	p := c.Policy
	if c.TargetNodeID != "" {
		return "migration"
	}
	if c.NodeID == "" {
		h := resources(p)
		h.ImageID = imageID(b.state, c, p)
		if b.state.Images[h.ImageID] == nil {
			return "image"
		}
		h, ok := b.place(p, h, nil)
		if !ok {
			return "capacity"
		}
		b.use(h)
		bind(c, h)
		return ""
	}
	n := b.state.Nodes[c.NodeID]
	if n == nil || !n.Online {
		return "node"
	}
	if migrationDue(c) && !slices.Contains(targets(p), c.NodeID) {
		return b.relocate(c, "migration")
	}
	if live(c) && c.RestartAt != "immediate" {
		return ""
	}
	h := resources(p)
	h.NodeID, h.ImageID = c.NodeID, c.ImageID
	if c.Desired != "running" && !p.ReserveCompute && c.Status != "pending" {
		h.CPUs, h.MemoryMiB = 0, 0
	}
	extra := difference(h, used(c))
	if extra.CPUs > 0 || extra.MemoryMiB > 0 || extra.DiskMiB > 0 {
		if !b.fits(extra) {
			if p.AutoMigrate && p.NodeID == "" && c.Desired == "running" && !live(c) {
				return b.relocate(c, "capacity")
			}
			return "capacity"
		}
		b.use(extra)
	}
	c.Allocation = h
	return ""
}

func (b *capacity) relocate(c *spec.Container, wait string) string {
	if h, ok := b.place(c.Policy, b.transfer(c, "", c.Policy), c); ok {
		b.use(h)
		c.TargetNodeID = h.NodeID
		return "migration"
	}
	return wait
}
