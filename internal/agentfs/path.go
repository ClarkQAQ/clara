package agentfs

import (
	"fmt"
	"net/url"
	"path"
	"strings"

	"clara/internal/blob"
)

func IsSSHWorkspace(cwd string) bool {
	scheme, _, ok := strings.Cut(cwd, "://")
	return ok && (strings.EqualFold(scheme, "ssh") || strings.EqualFold(scheme, "sftp"))
}

type Target struct {
	Scheme string
	Alias  string
	Path   string
}

const (
	MountRoot         = "/mnt"
	OutputRoot        = "/outputs"
	InstructionsPath  = blob.InstructionsPath
	MemoryPath        = blob.MemoryPath
	HomeGreetingsPath = blob.HomeGreetingsPath
	SharedRoot        = "/shared"
	DefaultCwd        = "local://" + MountRoot
)

type accountMount struct {
	path  string
	scope blob.Scope
}

var accountMounts = [...]accountMount{
	{InstructionsPath, blob.Instructions},
	{MemoryPath, blob.Memory},
	{HomeGreetingsPath, blob.HomeGreetings},
}

func ProjectPath(root string) string {
	return path.Join(MountRoot, root)
}

func WorkspaceName(root, name string) (string, bool) {
	if root == "" {
		return name, true
	}
	if name == root {
		return "/", true
	}
	tail, ok := strings.CutPrefix(name, root+"/")
	return "/" + tail, ok
}

func SpacePath(root, physical string) (string, bool) {
	name, err := blob.Clean(physical)
	if err != nil {
		return "", false
	}
	name, ok := WorkspaceName(root, name)
	if !ok {
		return "", false
	}
	return path.Join(MountRoot, name), true
}

func StoragePath(root, virtual string) (string, bool) {
	name, err := blob.Clean(virtual)
	if err != nil {
		return "", false
	}
	if name == MountRoot {
		if root == "" {
			return "/", true
		}
		return root, true
	}
	if tail, ok := strings.CutPrefix(name, MountRoot+"/"); ok {
		return path.Join("/", root, tail), true
	}
	return "", false
}

func pathIn(name, root string) bool {
	return name == root || strings.HasPrefix(name, root+"/")
}

// SharedPath splits a resolved workspace path into a share ID and the absolute
// path inside that share. The share root has a path of /.
func SharedPath(name string) (id string, relative string, ok bool) {
	tail, ok := strings.CutPrefix(name, SharedRoot+"/")
	if !ok || tail == "" {
		return "", "", false
	}
	id, relative, _ = strings.Cut(tail, "/")
	if !blob.ValidFileID(id) {
		return "", "", false
	}
	return id, "/" + relative, true
}

func WorkspaceCwd(cwd, root string) string {
	if cwd == "" || (root != "" && cwd == DefaultCwd) {
		return (Target{Scheme: "local", Path: ProjectPath(root)}).String()
	}
	return cwd
}

func ResolveWorkspace(raw, cwd, root string) (Target, error) {
	if strings.HasPrefix(raw, "/") && !strings.Contains(raw, "://") {
		name, err := blob.Clean(raw)
		if err != nil {
			return Target{}, err
		}
		if pathIn(name, MountRoot) || pathIn(name, SharedRoot) || pathIn(name, blob.LibraryFileRoot) || pathIn(name, OutputRoot) || name == InstructionsPath || name == MemoryPath || name == HomeGreetingsPath {
			return Target{Scheme: "local", Path: name}, nil
		}
	}
	if cwd == "" {
		cwd = WorkspaceCwd(cwd, root)
	}
	return Resolve(raw, cwd)
}

func Resolve(raw, cwd string) (Target, error) {
	if !strings.Contains(raw, "://") {
		if cwd == "" {
			cwd = "local:///"
		}
		base, err := Resolve(cwd, "")
		if err != nil {
			return Target{}, err
		}
		if strings.HasPrefix(raw, "/") {
			base.Path = raw
		} else {
			base.Path = strings.TrimSuffix(base.Path, "/") + "/" + raw
		}
		base.Path, err = blob.Clean(base.Path)
		return base, err
	}
	value, err := url.Parse(raw)
	if err != nil || value.User != nil || value.RawQuery != "" || value.Fragment != "" || value.ForceQuery || value.Opaque != "" {
		return Target{}, fmt.Errorf("invalid workspace URI")
	}
	switch value.Scheme {
	case "image":
		return Target{}, fmt.Errorf("image:// identifies an image. Use view with the same path on an image-capable model")
	case "local":
		if value.Host != "" {
			return Target{}, fmt.Errorf("local URI must use local:///path")
		}
	case "ssh", "sftp", "device":
		if value.Host == "" || value.Host != value.Hostname() {
			return Target{}, fmt.Errorf("workspace URI requires a device alias")
		}
	default:
		return Target{}, fmt.Errorf("unsupported workspace scheme")
	}
	name := value.Path
	if name == "" {
		name = "/"
	}
	name, err = blob.Clean(name)
	return Target{Scheme: value.Scheme, Alias: value.Host, Path: name}, err
}

func (t Target) String() string {
	return (&url.URL{Scheme: t.Scheme, Host: t.Alias, Path: t.Path, OmitHost: false}).String()
}
