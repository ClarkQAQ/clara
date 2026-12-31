package ledger

import (
	"cmp"
	"fmt"
	"math"
	"reflect"
	"slices"

	"clara/internal/selected/containers/cloud/spec"
	"clara/pkg/util/id"
)

type Grant struct {
	AccountID      string
	TierID         string
	SubscriptionID int64
	ValidUntil     int64
	Policy         spec.Policy
}

func restartAt(current, next spec.Policy) string {
	up := current.CPUs < next.CPUs || current.MemoryMiB < next.MemoryMiB || current.DiskMiB < next.DiskMiB
	down := current.CPUs > next.CPUs || current.MemoryMiB > next.MemoryMiB || current.DiskMiB > next.DiskMiB
	switch {
	case up && down:
		if next.Mixed != "earliest" {
			return next.Mixed
		}
		for _, timing := range []string{"immediate", "idle", "next_start"} {
			if next.Up == timing || next.Down == timing {
				return timing
			}
		}
	case up:
		return next.Up
	case down:
		return next.Down
	}
	return ""
}

func setPolicy(c *spec.Container, p spec.Policy) {
	c.Policy = p.Clone()
	c.RestartAt = ""
	if live(c) && c.Applied.CPUs > 0 {
		c.RestartAt = restartAt(c.Applied, p)
	}
}

func Resize(c *spec.Container, p spec.Policy) error {
	p.Normalize()
	if err := p.Valid(); err != nil {
		return err
	}
	if !reflect.DeepEqual(c.Policy, p) {
		setPolicy(c, p)
		c.Revision++
		c.GrantVersion++
	}
	return nil
}

func earlier(a, b *spec.Container) int {
	return cmp.Or(cmp.Compare(a.CreatedAt, b.CreatedAt), cmp.Compare(a.ID, b.ID))
}

func lessPreferred(c *spec.Container) int {
	switch {
	case c.NodeID == "" || c.Status == "pending":
		return 2
	case c.Grant == "retained":
		return 1
	default:
		return 0
	}
}

func order(slots []*spec.Container) {
	slices.SortFunc(slots, func(a, b *spec.Container) int {
		return cmp.Or(cmp.Compare(lessPreferred(a), lessPreferred(b)), cmp.Compare(b.Priority, a.Priority), earlier(a, b))
	})
}

func deadline(at, days int64) int64 {
	const day = 86400000
	if days > (math.MaxInt64-at)/day {
		return math.MaxInt64
	}
	return at + days*day
}

func expire(s *spec.State, c *spec.Container, now int64) {
	if c.Grant != "active" {
		return
	}
	if c.NodeID == "" {
		delete(s.Containers, c.ID)
		return
	}
	if c.ValidUntil > 0 && c.ValidUntil < now {
		now = c.ValidUntil
	}
	c.Grant = "retained"
	c.WakeID = ""
	c.Desired = "stopped"
	c.StopReason = "expired"
	c.RetainUntil = deadline(now, c.RetentionDays)
	c.Wait, c.RestartAt, c.TargetNodeID = "", "", ""
	c.Allocation = spec.Hold{}
	c.GrantVersion++
	c.Revision++
}

func restore(c *spec.Container) {
	c.Grant = "active"
	c.WakeID = ""
	c.RetainUntil = 0
	c.Desired = "stopped"
	c.StopReason = "idle"
	if c.ManualStop {
		c.StopReason = "manual"
	} else if c.Policy.Start == "immediate" || c.Policy.AlwaysRunning {
		c.Desired = "running"
		c.StopReason = ""
	}
}

func SyncManual(s *spec.State, c *spec.Container, now int64) {
	if c.ValidUntil != 0 && c.ValidUntil <= now {
		expire(s, c, now)
		return
	}
	if c.Grant == "retained" && c.RetainUntil > now {
		restore(c)
		c.GrantVersion++
		c.Revision++
	}
}

func ownerSlots(s *spec.State, account string, now int64) []*spec.Container {
	var slots []*spec.Container
	for _, c := range s.Containers {
		if c.AccountID == account && c.Source == "subscription" && available(c, now) {
			slots = append(slots, c)
		}
	}
	order(slots)
	return slots
}

func available(c *spec.Container, now int64) bool {
	return c.Grant == "active" || c.Grant == "retained" && c.RetainUntil > now
}

// Sync updates one account in the same transaction as its subscription change.
func Sync(s *spec.State, g Grant, now int64, plan []spec.Hold) {
	syncSlots(s, g, ownerSlots(s, g.AccountID, now), now, plan)
}

func SyncBatch(s *spec.State, grants map[string]Grant, now int64) {
	slots := make(map[string][]*spec.Container)
	for _, c := range s.Containers {
		if !available(c, now) {
			continue
		}
		g, ok := grants[c.AccountID]
		if !ok {
			expire(s, c, now)
			continue
		}
		if c.Source == "manual" {
			SyncManual(s, c, now)
			continue
		}
		if g.Policy.Count == 0 {
			expire(s, c, now)
			continue
		}
		slots[c.AccountID] = append(slots[c.AccountID], c)
	}
	for _, g := range grants {
		if g.Policy.Count == 0 {
			continue
		}
		order(slots[g.AccountID])
		syncSlots(s, g, slots[g.AccountID], now, nil)
	}
}

func syncSlots(s *spec.State, g Grant, slots []*spec.Container, now int64, plan []spec.Hold) {
	p := g.Policy
	p.Normalize()
	for i, c := range slots {
		if i >= p.Count {
			expire(s, c, now)
		}
	}
	for i := 0; i < p.Count; i++ {
		var c *spec.Container
		if i < len(slots) {
			c = slots[i]
		} else {
			c = &spec.Container{ID: id.New("ctr"), AccountID: g.AccountID, Name: fmt.Sprintf("Container %d", i+1), Source: "subscription", CreatedAt: now, Status: "pending"}
			s.Containers[c.ID] = c
		}
		if c.Grant != "active" || c.SubscriptionID != g.SubscriptionID || c.TierID != g.TierID || c.ValidUntil != g.ValidUntil || c.RetentionDays != s.Settings.RetentionDays || !reflect.DeepEqual(c.Policy, p) {
			setPolicy(c, p)
			c.TierID, c.SubscriptionID, c.ValidUntil = g.TierID, g.SubscriptionID, g.ValidUntil
			c.RetentionDays = s.Settings.RetentionDays
			if c.Grant != "active" {
				restore(c)
			}
			c.GrantVersion++
			c.Revision++
		}
		if i < len(plan) && plan[i].NodeID != "" {
			h := plan[i]
			switch {
			case c.NodeID == "":
				bind(c, h)
			case h.NodeID != c.NodeID:
				if c.TargetNodeID == "" && migrationDue(c) {
					c.TargetNodeID = h.NodeID
					c.Wait = "migration"
					c.Revision++
				}
			default:
				c.Allocation = resources(p)
				c.Allocation.NodeID = c.NodeID
			}
		}
	}
}
