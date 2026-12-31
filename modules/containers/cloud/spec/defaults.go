package spec

import (
	"math"
	"slices"
	"strings"
	"time"

	"clara/internal/apperror"
)

func NewState() State {
	s := State{Settings: Settings{RetentionDays: 7, ExportHours: 24, BackupDays: 7}}
	s.Normalize()
	return s
}

func initMap[V any](m *map[string]V) {
	if *m == nil {
		*m = map[string]V{}
	}
}

func (s *State) Normalize() {
	initMap(&s.Nodes)
	initMap(&s.Containers)
	initMap(&s.Images)
	initMap(&s.Volumes)
	initMap(&s.Artifacts)
	initMap(&s.Jobs)
	initMap(&s.Holds)
}

func (p *Policy) Normalize() {
	p.Placement = first(p.Placement, "balanced")
	p.Admission = first(p.Admission, "queue")
	p.NodeChange = first(p.NodeChange, "keep")
	p.Up = first(p.Up, "next_start")
	p.Down = first(p.Down, "immediate")
	p.Mixed = first(p.Mixed, "earliest")
	p.Start = first(p.Start, "on_demand")
	p.Command = first(p.Command, "workspace")
	p.Exit = first(p.Exit, "keep")
	p.Restart = first(p.Restart, "command")
	if p.IdleMinutes == 0 {
		p.IdleMinutes = 30
	}
}

func first(value, fallback string) string {
	if value == "" {
		return fallback
	}
	return value
}

func (p Policy) Valid() error {
	p.Normalize()
	if p.Count < 0 || p.CPUs <= 0 || p.MemoryMiB <= 0 || p.DiskMiB <= 0 ||
		p.MemoryMiB > math.MaxInt64>>20 || p.DiskMiB > math.MaxInt64>>20 {
		return apperror.New("container_invalid_resources", "Invalid container count, CPU, memory or writable disk size")
	}
	if p.NodeID != "" && len(p.NodeIDs) > 0 {
		return apperror.New("container_invalid_target", "Choose a single target or a list of nodes")
	}
	seen := make(map[string]bool)
	for _, id := range p.NodeIDs {
		if strings.TrimSpace(id) == "" || seen[id] {
			return apperror.New("container_invalid_target", "Choose distinct container nodes")
		}
		seen[id] = true
	}
	valid := func(value string, options ...string) bool { return slices.Contains(options, value) }
	resize := func(value string) bool { return valid(value, "next_start", "idle", "immediate") }
	if !valid(p.Placement, "balanced", "priority") || !valid(p.Admission, "queue", "strict") ||
		!valid(p.NodeChange, "keep", "next_start", "immediate") || !resize(p.Up) || !resize(p.Down) ||
		(p.Mixed != "earliest" && !resize(p.Mixed)) || !valid(p.Start, "on_demand", "immediate") ||
		!valid(p.Command, "workspace", "image", "custom") || p.Command == "custom" && strings.TrimSpace(p.Script) == "" ||
		!valid(p.Exit, "keep", "stop", "restart") || !valid(p.Restart, "command", "container") ||
		p.MaxRetries < 0 || p.IdleMinutes < 0 || p.IdleMinutes > math.MaxInt64/int64(time.Minute) {
		return apperror.New("container_invalid_policy", "Invalid container policy")
	}
	return nil
}

// Entitlement is the part of a policy that affects the purchased resources.
func (p Policy) Entitlement() Policy {
	if p.Count == 0 {
		return Policy{}
	}
	return Policy{Count: p.Count, CPUs: p.CPUs, MemoryMiB: p.MemoryMiB, DiskMiB: p.DiskMiB}
}

func (p Policy) Clone() Policy {
	p.NodeIDs = slices.Clone(p.NodeIDs)
	return p
}
