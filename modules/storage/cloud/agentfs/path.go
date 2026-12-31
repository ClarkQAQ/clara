package agentfs

import (
	"errors"
	"path"
	"strings"

	"clara/internal/selected/storage/cloud"
	"clara/pkg/tool/fs/workspace"
)

func IsSSHWorkspace(cwd string) bool {
	scheme, _, ok := strings.Cut(cwd, "://")
	return ok && (strings.EqualFold(scheme, "ssh") || strings.EqualFold(scheme, "sftp"))
}

type Target workspace.Target

func (t Target) String() string { return workspace.Target(t).String() }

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
	target, err := workspace.Resolver{MaxPathBytes: blob.MaxPathBytes}.Resolve(raw, cwd)
	if errors.Is(err, workspace.ErrImageReference) {
		return Target{}, errors.New("image:// identifies an image. Use view with the same path on an image-capable model")
	}
	return Target(target), err
}
