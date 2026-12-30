package ledger

import (
	"slices"

	"clara/internal/container/spec"
)

type capacity struct {
	state    *spec.State
	free     map[string]spec.Hold
	images   map[string]map[string]bool
	attached map[string]int64
	cleanup  map[string]map[string]bool
}

func mib(bytes int64) int64 {
	if bytes <= 0 {
		return 0
	}
	return 1 + (bytes-1)>>20
}

func budget(s *spec.State) *capacity {
	b := &capacity{state: s, free: make(map[string]spec.Hold), images: make(map[string]map[string]bool), attached: make(map[string]int64), cleanup: make(map[string]map[string]bool)}
	for _, n := range s.Nodes {
		b.free[n.ID] = spec.Hold{NodeID: n.ID, CPUs: n.CPUs, MemoryMiB: n.MemoryMiB, DiskMiB: n.DiskMiB}
		b.images[n.ID] = map[string]bool{}
		for _, image := range n.ImageIDs {
			b.use(spec.Hold{NodeID: n.ID, ImageID: image})
		}
	}
	for _, volume := range s.Volumes {
		b.use(spec.Hold{NodeID: volume.NodeID, DiskMiB: volume.SizeMiB})
		if volume.ContainerID != "" {
			b.attached[volume.ContainerID] += volume.SizeMiB
		}
	}
	for _, c := range s.Containers {
		b.use(used(c))
		if c.TargetNodeID != "" {
			b.use(b.transfer(c, c.TargetNodeID, c.Policy))
		}
	}
	for _, job := range s.Jobs {
		if job.Action != "migrate" || job.State == "done" || job.State == "failed" || job.Phase != "cleanup" && job.Phase != "rollback" {
			continue
		}
		nodeID := job.NodeID
		if job.Phase == "rollback" {
			nodeID = job.Destination
		}
		b.use(spec.Hold{NodeID: nodeID, DiskMiB: job.SourceDiskMiB})
		if b.cleanup[job.Target] == nil {
			b.cleanup[job.Target] = map[string]bool{}
		}
		b.cleanup[job.Target][nodeID] = true
	}
	for _, holds := range s.Holds {
		for _, h := range holds {
			b.use(h)
		}
	}
	return b
}

func (b *capacity) cost(h spec.Hold) spec.Hold {
	if image := b.state.Images[h.ImageID]; image != nil && !b.images[h.NodeID][h.ImageID] {
		h.DiskMiB += mib(image.Size)
	}
	return h
}

func (b *capacity) use(h spec.Hold) {
	f, ok := b.free[h.NodeID]
	if !ok {
		return
	}
	h = b.cost(h)
	f.CPUs -= h.CPUs
	f.MemoryMiB -= h.MemoryMiB
	f.DiskMiB -= h.DiskMiB
	b.free[h.NodeID] = f
	if h.ImageID != "" {
		b.images[h.NodeID][h.ImageID] = true
	}
}

func (b *capacity) fits(h spec.Hold) bool {
	n := b.state.Nodes[h.NodeID]
	if n == nil || !n.Online || n.Disabled {
		return false
	}
	image := b.state.Images[h.ImageID]
	if h.ImageID != "" && (image == nil || len(n.Platforms) > 0 && !slices.Contains(n.Platforms, image.Platform)) {
		return false
	}
	f := b.free[n.ID]
	h = b.cost(h)
	return h.CPUs <= f.CPUs && h.MemoryMiB <= f.MemoryMiB && h.DiskMiB <= f.DiskMiB
}

func Fits(s *spec.State, n *spec.Node, cpus int, memoryMiB, diskMiB int64) bool {
	return n != nil && budget(s).fits(spec.Hold{NodeID: n.ID, CPUs: cpus, MemoryMiB: memoryMiB, DiskMiB: diskMiB})
}

func live(c *spec.Container) bool {
	return c.Status == "running" || c.Status == "starting" || c.Status == "stopping" || c.RunID != ""
}

func resources(p spec.Policy) spec.Hold {
	return spec.Hold{CPUs: p.CPUs, MemoryMiB: p.MemoryMiB, DiskMiB: p.DiskMiB}
}

func used(c *spec.Container) spec.Hold {
	h := resources(c.Applied)
	if h.DiskMiB == 0 {
		h = resources(c.Policy)
	}
	h.NodeID, h.ImageID = c.NodeID, c.ImageID
	if !live(c) && c.Status != "pending" {
		h.CPUs, h.MemoryMiB = 0, 0
	}
	if c.Grant == "active" && c.Allocation.NodeID == c.NodeID {
		if c.Desired == "running" || c.Policy.ReserveCompute || c.Status == "pending" {
			h.CPUs = max(h.CPUs, c.Allocation.CPUs)
			h.MemoryMiB = max(h.MemoryMiB, c.Allocation.MemoryMiB)
		}
		h.DiskMiB = max(h.DiskMiB, c.Allocation.DiskMiB)
	}
	h.DiskMiB = max(h.DiskMiB, mib(c.Usage.DiskBytes))
	return h
}

func difference(h, prior spec.Hold) spec.Hold {
	h.CPUs = max(0, h.CPUs-prior.CPUs)
	h.MemoryMiB = max(0, h.MemoryMiB-prior.MemoryMiB)
	h.DiskMiB = max(0, h.DiskMiB-prior.DiskMiB)
	return h
}

func (b *capacity) transfer(c *spec.Container, nodeID string, p spec.Policy) spec.Hold {
	h := resources(p)
	h.NodeID, h.ImageID = nodeID, c.ImageID
	h.DiskMiB = max(h.DiskMiB, mib(c.Usage.DiskBytes)) + b.attached[c.ID]
	return h
}

func rank(n *spec.Node, p spec.Policy) int {
	if n == nil {
		return -1
	}
	if p.NodeID != "" {
		if p.NodeID == n.ID {
			return 0
		}
		return -1
	}
	for i, id := range p.PoolIDs {
		if slices.Contains(n.PoolIDs, id) {
			if p.Placement == "priority" {
				return i
			}
			return 0
		}
	}
	return -1
}

func (b *capacity) place(p spec.Policy, request spec.Hold, source *spec.Container) (spec.Hold, bool) {
	var best spec.Hold
	var bestRank int
	var bestScore float64
	var cached bool
	for id, n := range b.state.Nodes {
		r := rank(n, p)
		if source != nil && (id == source.NodeID || b.cleanup[source.ID][id]) || r < 0 || best.NodeID != "" && r > bestRank {
			continue
		}
		h := request
		h.NodeID = id
		if !b.fits(h) {
			continue
		}
		f, cost := b.free[id], b.cost(h)
		score := min(float64(f.CPUs-cost.CPUs)/float64(max(n.CPUs, 1)), float64(f.MemoryMiB-cost.MemoryMiB)/float64(max(n.MemoryMiB, 1)), float64(f.DiskMiB-cost.DiskMiB)/float64(max(n.DiskMiB, 1)))
		hit := slices.Contains(n.ImageIDs, h.ImageID)
		if best.NodeID == "" || r < bestRank || score > bestScore || score == bestScore && (hit && !cached || hit == cached && id < best.NodeID) {
			best, bestRank, bestScore, cached = h, r, score, hit
		}
	}
	return best, best.NodeID != ""
}

// ReserveImage accounts for a prefetch and deployment using the same image.
// Each node pays for a version once, including while a transfer is in flight.
func ReserveImage(s *spec.State, key, nodeID, imageID string) error {
	h := spec.Hold{NodeID: nodeID, ImageID: imageID}
	if prior, ok := s.Holds[key]; ok {
		if len(prior) == 1 && prior[0] == h {
			return nil
		}
		return ErrCapacity
	}
	if s.Images[imageID] == nil || !budget(s).fits(h) {
		return ErrCapacity
	}
	s.Holds[key] = []spec.Hold{h}
	return nil
}
