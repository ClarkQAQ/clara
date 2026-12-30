// Package spec defines the shared control state for Clara's Podkit nodes.
package spec

type Policy struct {
	Count          int      `json:"count"`
	PoolIDs        []string `json:"poolIds,omitempty"`
	NodeID         string   `json:"nodeId,omitempty"`
	Placement      string   `json:"placement,omitempty"`  // balanced, priority
	Admission      string   `json:"admission,omitempty"`  // queue, strict
	PoolChange     string   `json:"poolChange,omitempty"` // keep, next_start, immediate
	Up             string   `json:"up,omitempty"`         // next_start, idle, immediate
	Down           string   `json:"down,omitempty"`
	Mixed          string   `json:"mixed,omitempty"`
	CPUs           int      `json:"cpus"`
	MemoryMiB      int64    `json:"memoryMiB"`
	DiskMiB        int64    `json:"diskMiB"`
	ImageID        string   `json:"imageId,omitempty"`
	Start          string   `json:"start,omitempty"` // on_demand, immediate
	AlwaysRunning  bool     `json:"alwaysRunning,omitempty"`
	IdleMinutes    int64    `json:"idleMinutes,omitempty"`
	ReserveCompute bool     `json:"reserveCompute,omitempty"`
	AutoMigrate    bool     `json:"autoMigrate,omitempty"`
	Offline        bool     `json:"offline,omitempty"`
	Command        string   `json:"command,omitempty"` // workspace, image, custom
	Script         string   `json:"script,omitempty"`
	Exit           string   `json:"exit,omitempty"`       // keep, stop, restart
	Restart        string   `json:"restart,omitempty"`    // command, container
	MaxRetries     int      `json:"maxRetries,omitempty"` // zero means unlimited
}
type Settings struct {
	DefaultImageID string `json:"defaultImageId"`
	RetentionDays  int64  `json:"retentionDays"`
	ExportHours    int64  `json:"exportHours"`
	BackupDays     int64  `json:"backupDays"`
}
type Hold struct {
	NodeID    string `json:"nodeId"`
	CPUs      int    `json:"cpus"`
	MemoryMiB int64  `json:"memoryMiB"`
	DiskMiB   int64  `json:"diskMiB"`
	ImageID   string `json:"imageId,omitempty"`
}
type State struct {
	Holds      map[string][]Hold     `json:"holds,omitempty"`
	Settings   Settings              `json:"settings"`
	Pools      map[string]*Pool      `json:"pools"`
	Nodes      map[string]*Node      `json:"nodes"`
	Containers map[string]*Container `json:"containers"`
	Images     map[string]*Image     `json:"images"`
	Volumes    map[string]*Volume    `json:"volumes"`
	Artifacts  map[string]*Artifact  `json:"artifacts"`
	Jobs       map[string]*Job       `json:"jobs"`
}
type Pool struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}
type Node struct {
	Platforms    []string `json:"platforms,omitempty"`
	ID           string   `json:"id"`
	Name         string   `json:"name"`
	PoolIDs      []string `json:"poolIds"`
	CPUs         int      `json:"cpus"`
	MemoryMiB    int64    `json:"memoryMiB"`
	DiskMiB      int64    `json:"diskMiB"`
	Disconnect   string   `json:"disconnect"` // continue, immediate, grace
	GraceSeconds int64    `json:"graceSeconds"`
	Reconnect    string   `json:"reconnect"` // policy, previous, manual
	Disabled     bool     `json:"disabled"`
	Online       bool     `json:"online"`
	LastSeenAt   int64    `json:"lastSeenAt"`
	ImageIDs     []string `json:"imageIds"`
	TokenHash    string   `json:"tokenHash,omitempty"`
}
type Container struct {
	WakeID         string `json:"wakeId,omitempty"`
	Allocation     Hold   `json:"allocation,omitzero"`
	SubscriptionID int64  `json:"subscriptionId,omitempty"`
	GrantVersion   int64  `json:"grantVersion"`
	BindingVersion int64  `json:"bindingVersion"`
	ManualStop     bool   `json:"manualStop,omitempty"`
	ID             string `json:"id"`
	AccountID      string `json:"accountId"`
	Name           string `json:"name"`
	Source         string `json:"source"` // manual, subscription
	TierID         string `json:"tierId,omitempty"`
	Priority       int    `json:"priority"`
	CreatedAt      int64  `json:"createdAt"`
	ValidUntil     int64  `json:"validUntil"`
	RetainUntil    int64  `json:"retainUntil"`
	RetentionDays  int64  `json:"retentionDays"`
	Grant          string `json:"grant"` // active, retained, deleting
	Policy         Policy `json:"policy"`
	Applied        Policy `json:"applied"`
	ImageID        string `json:"imageId"`
	NodeID         string `json:"nodeId"`
	TargetNodeID   string `json:"targetNodeId,omitempty"`
	Desired        string `json:"desired"`    // running, stopped
	StopReason     string `json:"stopReason"` // manual, idle, expired, disconnect, exit
	Status         string `json:"status"`     // pending, stopped, running, starting, stopping, error
	Wait           string `json:"wait,omitempty"`
	Error          string `json:"error,omitempty"`
	Revision       int64  `json:"revision"`
	RestartAt      string `json:"restartAt,omitempty"` // immediate, idle, next_start
	RunID          string `json:"runId,omitempty"`
	Usage          Usage  `json:"usage,omitzero"`
}
type Usage struct {
	CPUPercent  float64          `json:"cpuPercent"`
	MemoryBytes int64            `json:"memoryBytes"`
	DiskBytes   int64            `json:"diskBytes"`
	Volumes     map[string]int64 `json:"volumes,omitempty"`
	Tasks       int              `json:"tasks"`
	ExitCode    *int             `json:"exitCode,omitempty"`
	Retry       int              `json:"retry"`
	At          int64            `json:"at"`
}
type Image struct {
	Checksum string `json:"checksum,omitempty"`
	ID       string `json:"id"`
	Name     string `json:"name"`
	Platform string `json:"platform"`
	Digest   string `json:"digest"`
	Size     int64  `json:"size"`
}
type Volume struct {
	DetachingFrom string `json:"detachingFrom,omitempty"`
	ID            string `json:"id"`
	Name          string `json:"name"`
	NodeID        string `json:"nodeId"`
	SizeMiB       int64  `json:"sizeMiB"`
	ContainerID   string `json:"containerId"`
	Path          string `json:"path"`
	Retain        bool   `json:"retain"`
}
type Artifact struct {
	Digest      string `json:"digest,omitempty"`
	ID          string `json:"id"`
	Name        string `json:"name"`
	ContainerID string `json:"containerId"`
	Kind        string `json:"kind"`
	Size        int64  `json:"size"`
	ExpiresAt   int64  `json:"expiresAt"`
}
type Job struct {
	SourceDiskMiB int64    `json:"sourceDiskMiB,omitempty"`
	NodeID        string   `json:"nodeId,omitempty"`
	Destination   string   `json:"destination,omitempty"`
	Phase         string   `json:"phase,omitempty"`
	ArtifactID    string   `json:"artifactId,omitempty"`
	ImageID       string   `json:"imageId,omitempty"`
	Binding       int64    `json:"binding,omitempty"`
	Bytes         int64    `json:"bytes,omitempty"`
	Total         int64    `json:"total,omitempty"`
	Digest        string   `json:"digest,omitempty"`
	VolumeIDs     []string `json:"volumeIds,omitempty"`

	ID        string `json:"id"`
	Action    string `json:"action"`
	Target    string `json:"target"`
	State     string `json:"state"`
	Error     string `json:"error,omitempty"`
	CreatedAt int64  `json:"createdAt"`
}
