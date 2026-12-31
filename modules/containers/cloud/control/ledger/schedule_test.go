package ledger

import (
	"errors"
	"testing"

	"clara/internal/selected/containers/cloud/spec"
)

func nodeFixture() (spec.State, spec.Policy) {
	s := spec.NewState()
	s.Nodes["a"] = &spec.Node{ID: "a", CPUs: 2, MemoryMiB: 2048, DiskMiB: 4096, Online: true}
	s.Nodes["b"] = &spec.Node{ID: "b", CPUs: 4, MemoryMiB: 4096, DiskMiB: 8192, Online: true}
	s.Images["img"] = &spec.Image{ID: "img", Size: 256 << 20, Platform: "linux/amd64", Digest: "v1"}
	s.Settings.DefaultImageID = "img"
	p := spec.Policy{Count: 1, CPUs: 2, MemoryMiB: 2048, DiskMiB: 1024, NodeIDs: []string{"a", "b"}}
	p.Normalize()
	return s, p
}

func TestNodeCapacityAndImageSpace(t *testing.T) {
	s, p := nodeFixture()
	p.Count = 3
	holds, err := Plan(&s, "user", p, 1)
	if err != nil || holds[0].NodeID != "b" || holds[1].NodeID != "a" || holds[2].NodeID != "b" {
		t.Fatalf("balanced placement %+v: %v", holds, err)
	}
	p.Placement = "priority"
	holds, err = Plan(&s, "user", p, 1)
	if err != nil || holds[0].NodeID != "a" {
		t.Fatalf("node priority: %+v %v", holds, err)
	}
	p.Count = 4
	if _, err := Plan(&s, "user", p, 1); !errors.Is(err, ErrCapacity) {
		t.Fatal("node capacity exceeded")
	}
	s.Holds["order"] = holds
	s.Volumes["disk"] = &spec.Volume{ID: "disk", NodeID: "b", SizeMiB: 64}
	if Fits(&s, s.Nodes["b"], 1, 0, 0) || !Fits(&s, s.Nodes["b"], 0, 0, 5824) || Fits(&s, s.Nodes["b"], 0, 0, 5825) {
		t.Fatal("image, attached volume and reservations were not charged once")
	}
	delete(s.Holds, "order")
	s.Nodes["a"].Platforms = []string{"linux/arm64"}
	p.Count = 1
	holds, err = Plan(&s, "user", p, 1)
	if err != nil || holds[0].NodeID != "b" {
		t.Fatal("incompatible platform accepted")
	}
}

func TestExplicitNodeTargets(t *testing.T) {
	s, p := nodeFixture()
	s.Nodes["a"].Online = false
	p.NodeIDs = nil
	if _, err := Plan(&s, "user", p, 1); !errors.Is(err, ErrCapacity) {
		t.Fatal("empty selection allowed placement")
	}
	p.NodeID = "a"
	if _, err := Plan(&s, "user", p, 1); !errors.Is(err, ErrCapacity) {
		t.Fatal("pinned request fell back to an unselected node")
	}
	p.NodeID = ""
	p.NodeIDs = []string{"a"}
	p.AutoMigrate = true
	c := &spec.Container{ID: "c", Source: "manual", Grant: "active", Policy: p, Status: "pending"}
	s.Containers[c.ID] = c
	Schedule(&s, 1)
	if c.NodeID != "" || c.Wait != "capacity" {
		t.Fatal("queued request fell back to an unselected node")
	}
	s.Nodes["a"].Online = true
	Schedule(&s, 2)
	if c.NodeID != "a" || c.Policy.NodeID != "a" || c.Applied.NodeID != "a" || len(c.Policy.NodeIDs) != 0 || c.Policy.AutoMigrate {
		t.Fatalf("manual assignment did not pin its first binding: %+v", c)
	}
}

func TestPlanNodeChangeWithoutResize(t *testing.T) {
	s, p := nodeFixture()
	c := &spec.Container{ID: "c", AccountID: "user", Source: "subscription", NodeID: "a", ImageID: "img",
		Grant: "active", Status: "running", Desired: "running", Policy: p, Applied: p}
	s.Containers[c.ID] = c
	s.Volumes["v"] = &spec.Volume{ID: "v", NodeID: "a", ContainerID: c.ID, SizeMiB: 500}
	p.NodeIDs = []string{"b"}
	s.Nodes["b"].CPUs = p.CPUs
	s.Nodes["b"].DiskMiB = p.DiskMiB + 500 + 256 - 1
	holds, err := Plan(&s, "user", p, 1)
	if err != nil || len(holds) != 1 || holds[0] != (spec.Hold{}) {
		t.Fatalf("keep should preserve the current binding: %+v %v", holds, err)
	}
	p.NodeChange = "next_start"
	if _, err := Plan(&s, "user", p, 1); !errors.Is(err, ErrCapacity) {
		t.Fatal("admitted migration without space for the volume and image")
	}
	s.Nodes["b"].DiskMiB++
	for _, timing := range []string{"next_start", "immediate"} {
		p.NodeChange = timing
		holds, err = Plan(&s, "user", p, 1)
		if err != nil || len(holds) != 1 || holds[0].NodeID != "b" || holds[0].DiskMiB != p.DiskMiB+500 {
			t.Fatalf("missing destination hold: %+v %v", holds, err)
		}
		Sync(&s, Grant{AccountID: "user", Policy: p}, 1, holds)
		Schedule(&s, 1)
		if timing == "next_start" && c.TargetNodeID != "" || timing == "immediate" && c.TargetNodeID != "b" {
			t.Fatalf("wrong migration timing for %s: %+v", timing, c)
		}
	}
	if _, err := Plan(&s, "user", p, 2); err != nil {
		t.Fatalf("in-flight destination was charged twice: %v", err)
	}
}

func TestMigrationAndIdleCapacity(t *testing.T) {
	s, p := nodeFixture()
	p.Placement = "priority"
	c := &spec.Container{ID: "c", Source: "subscription", Grant: "active", Policy: p, Desired: "stopped", Status: "pending"}
	s.Containers[c.ID] = c
	Schedule(&s, 1)
	if c.NodeID != "a" || Fits(&s, s.Nodes["a"], 1, 0, 0) {
		t.Fatal("initial admission")
	}
	c.Status = "stopped"
	Schedule(&s, 2)
	if !Fits(&s, s.Nodes["a"], 2, 2048, 2816) {
		t.Fatal("stopping did not release compute")
	}
	c.Policy.ReserveCompute = true
	Schedule(&s, 3)
	if Fits(&s, s.Nodes["a"], 1, 0, 0) {
		t.Fatal("stopped instance lost reserved compute")
	}
	c.Policy.ReserveCompute = false
	Schedule(&s, 4)
	s.Holds["order"] = []spec.Hold{{NodeID: "a", CPUs: 2, MemoryMiB: 2048}}
	c.Desired = "running"
	Schedule(&s, 5)
	if c.Wait != "capacity" || c.TargetNodeID != "" {
		t.Fatal("idle wake did not queue at source")
	}
	c.Policy.AutoMigrate = true
	c.Policy.NodeID = "a"
	c.Policy.NodeIDs = nil
	Schedule(&s, 6)
	if c.TargetNodeID != "" {
		t.Fatal("pinned instance migrated")
	}
	c.Policy.NodeID = ""
	c.Policy.NodeIDs = []string{"a", "b"}
	s.Volumes["v"] = &spec.Volume{ID: "v", NodeID: "a", SizeMiB: 500, ContainerID: c.ID}
	Schedule(&s, 7)
	if c.TargetNodeID != "b" || c.Wait != "migration" || c.NodeID != "a" || Fits(&s, s.Nodes["b"], 3, 0, 0) || Fits(&s, s.Nodes["b"], 0, 0, 6413) {
		t.Fatalf("expected source and destination reservation: %+v", c)
	}
}

func TestResizeAndNodeChange(t *testing.T) {
	s, p := nodeFixture()
	c := &spec.Container{ID: "c", NodeID: "a", ImageID: "img", Source: "subscription", Grant: "active", Applied: p, Policy: p, Desired: "running", Status: "running"}
	s.Containers[c.ID] = c
	p.NodeIDs = []string{"b"}
	p.NodeChange = "next_start"
	p.CPUs++
	if err := Resize(c, p); err != nil {
		t.Fatal(err)
	}
	Schedule(&s, 1)
	if c.RestartAt != "next_start" || c.TargetNodeID != "" {
		t.Fatal("deferred upgrade interrupted active workload")
	}
	p.MemoryMiB--
	if err := Resize(c, p); err != nil {
		t.Fatal(err)
	}
	s.Nodes["b"].Online = false
	Schedule(&s, 2)
	if c.RestartAt != "immediate" || c.Wait != "migration" || c.TargetNodeID != "" {
		t.Fatal("mixed resize did not honor earliest trigger")
	}
	s.Nodes["b"].Online = true
	Schedule(&s, 3)
	if c.TargetNodeID != "b" {
		t.Fatal("capacity recovery did not admit migration")
	}
	c.ManualStop = true
	Schedule(&s, 4)
	if c.Desired != "stopped" || c.StopReason != "manual" {
		t.Fatal("migration overrode manual stop")
	}
}

func TestSubscriptionQueueAndRetention(t *testing.T) {
	s, p := nodeFixture()
	p.Count = 3
	p.NodeIDs = []string{"a"}
	p.Start = "immediate"
	g := Grant{AccountID: "owner", TierID: "tier", SubscriptionID: 9, ValidUntil: 100, Policy: p}
	Sync(&s, g, 1, nil)
	Schedule(&s, 1)
	if len(s.Containers) != 3 {
		t.Fatal("missing demand")
	}
	var delivered *spec.Container
	for _, c := range s.Containers {
		if c.NodeID != "" {
			delivered = c
			c.Status = "running"
		} else {
			c.Priority = 5
		}
	}
	if delivered == nil {
		t.Fatal("no delivery")
	}
	g.ValidUntil = 200
	Sync(&s, g, 2, nil)
	Schedule(&s, 2)
	if len(s.Containers) != 3 || s.Containers[delivered.ID].ValidUntil != 200 {
		t.Fatal("renewal duplicated pending slots")
	}
	g.Policy.Count = 1
	Sync(&s, g, 3, nil)
	if len(s.Containers) != 1 || delivered.Grant != "active" {
		t.Fatal("queued slots displaced delivered data")
	}
	delivered.ManualStop = true
	Sync(&s, Grant{AccountID: "owner"}, 250, nil)
	if delivered.Grant != "retained" || delivered.RetainUntil != 200+7*86400000 || delivered.Desired != "stopped" {
		t.Fatalf("incorrect retention: %+v", delivered)
	}
	g.ValidUntil = 1000
	s.Settings.DefaultImageID = "new"
	Sync(&s, g, 300, nil)
	if len(s.Containers) != 1 || delivered.Grant != "active" || delivered.ImageID != "img" || delivered.Desired != "stopped" || delivered.StopReason != "manual" {
		t.Fatal("restore lost identity, image or manual stop")
	}
}

func TestMigrationSourceReleasedOnlyAfterCleanup(t *testing.T) {
	s, p := nodeFixture()
	c := &spec.Container{ID: "c", NodeID: "b", ImageID: "img", Grant: "active", Status: "stopped", Policy: p, Applied: p}
	s.Containers[c.ID] = c
	j := &spec.Job{ID: "m", Action: "migrate", Phase: "cleanup", State: "waiting", NodeID: "a", Target: c.ID, SourceDiskMiB: 1536}
	s.Jobs[j.ID] = j
	if Fits(&s, s.Nodes["a"], 0, 0, 2561) || !Fits(&s, s.Nodes["a"], 0, 0, 2560) {
		t.Fatal("uncleaned source disk miscounted")
	}
	if err := Migrate(&s, c, s.Nodes["a"]); !errors.Is(err, ErrCapacity) {
		t.Fatal("migrated back to source with cleanup in flight")
	}
	j.State = "done"
	if !Fits(&s, s.Nodes["a"], 0, 0, 4096) {
		t.Fatal("cleanup retained source capacity")
	}
	if err := Migrate(&s, c, s.Nodes["a"]); err != nil {
		t.Fatal(err)
	}
}

func TestImageDistributionBudget(t *testing.T) {
	s, _ := nodeFixture()
	s.Nodes["a"].DiskMiB = 255
	if err := ReserveImage(&s, "first", "a", "img"); !errors.Is(err, ErrCapacity) {
		t.Fatal("admitted image over disk capacity")
	}
	s.Nodes["a"].DiskMiB = 256
	for _, key := range []string{"first", "first", "second"} {
		if err := ReserveImage(&s, key, "a", "img"); err != nil {
			t.Fatal(err)
		}
	}
	if len(s.Holds) != 2 || Fits(&s, s.Nodes["a"], 0, 0, 1) {
		t.Fatal("incorrect active transfer accounting")
	}
	delete(s.Holds, "first")
	delete(s.Holds, "second")
	s.Nodes["a"].ImageIDs = []string{"img"}
	if err := ReserveImage(&s, "third", "a", "img"); err != nil {
		t.Fatal("existing cached image was charged again")
	}
}

func TestRetainAndRestoreDeliveredInstances(t *testing.T) {
	for _, mode := range []string{"oldest", "priority"} {
		t.Run(mode, func(t *testing.T) {
			st, p := nodeFixture()
			g := Grant{AccountID: "owner", TierID: "team", Policy: p}
			for _, image := range []string{"tier", "manual", "replacement"} {
				st.Images[image] = &spec.Image{ID: image, Digest: image, Platform: "linux/amd64"}
			}
			resize := func(count int, now int64) {
				t.Helper()
				g.Policy.Count = count
				Sync(&st, g, now, nil)
				Schedule(&st, now)
				for _, c := range st.Containers {
					if c.NodeID == "" {
						t.Fatal("fixture queued an instance")
					}
					c.Status = "stopped"
				}
			}
			resize(1, 1)
			g.Policy.ImageID = "tier"
			resize(2, 2)
			g.Policy.ImageID = ""
			st.Settings.DefaultImageID = "replacement"
			resize(3, 3)
			instances := ownerSlots(&st, "owner", 3)
			if len(instances) != 3 {
				t.Fatal(len(instances))
			}
			want := instances[0]
			if mode == "priority" {
				want = instances[2]
				want.Priority = 1
			}
			resize(1, 4)
			for _, c := range instances {
				if (c.Grant == "active") != (c == want) || c != want && (c.Grant != "retained" || c.RetainUntil != 4+7*86400000) {
					t.Fatalf("incorrect retention: %+v", c)
				}
			}
			resize(3, 4+7*86400000-1)
			if len(st.Containers) != 3 {
				t.Fatal("allocated replacements before the deadline")
			}
			for idx, image := range []string{"img", "tier", "replacement"} {
				c := st.Containers[instances[idx].ID]
				if c == nil || c.Grant != "active" || c.ImageID != image {
					t.Fatalf("lost original binding or changed image: %+v", c)
				}
			}
			p.ImageID = "manual"
			if imageID(&st, nil, p) != "manual" {
				t.Fatal("global image overrode explicit image")
			}
		})
	}
}
