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
	MountRoot               = "/mnt"
	SpaceRoot               = MountRoot + "/space"
	AccountLibraryRoot      = MountRoot + "/account"
	InstructionsPath        = MountRoot + "/AGENTS.md"
	MemoryPath              = MountRoot + "/MEMORY.md"
	HomeGreetingsPath       = MountRoot + blob.HomeGreetingsPath
	IndexRoot               = MountRoot + "/index"
	SkillPacksRoot          = MountRoot + "/skill-packs"
	StickerPacksRoot        = MountRoot + "/sticker-packs"
	ProjectInstructionsRoot = MountRoot + "/project"
	ProjectInstructionsPath = ProjectInstructionsRoot + "/AGENTS.md"
	WikiRoot                = MountRoot + "/wiki"
	SharedRoot              = MountRoot + "/shared"
	DefaultCwd              = "local://" + SpaceRoot
)

type accountMount struct {
	path, legacy, file string
	scope              blob.Scope
}

var accountMounts = [...]accountMount{
	{path: InstructionsPath, legacy: "/AGENTS.md", file: blob.InstructionsPath, scope: blob.Instructions},
	{path: MemoryPath, file: blob.MemoryPath, scope: blob.Memory},
	{path: HomeGreetingsPath, file: blob.HomeGreetingsPath, scope: blob.HomeGreetings},
	{path: IndexRoot, scope: blob.Index},
	{path: SkillPacksRoot, scope: blob.SkillPacks},
	{path: StickerPacksRoot, scope: blob.StickerPacks},
}

func WorkspacePath(root, name string) string {
	if root == "" {
		return name
	}
	name = path.Clean("/" + name)
	if _, ok := WorkspaceName(root, name); ok {
		return name
	}
	return path.Join(root, name)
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
	return path.Join(SpaceRoot, name), true
}

func StoragePath(root, virtual string) (string, bool) {
	name, err := blob.Clean(virtual)
	if err != nil {
		return "", false
	}
	if name == SpaceRoot {
		if root == "" {
			return "/", true
		}
		return root, true
	}
	if tail, ok := strings.CutPrefix(name, SpaceRoot+"/"); ok {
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

// Legacy paths resolve to the same entries without adding a second directory tree.
func virtualPath(root, name string) string {
	if name == "/" || pathIn(name, MountRoot) {
		return name
	}
	if root != "" {
		if virtual, ok := SpacePath(root, name); ok {
			return virtual
		}
	} else {
		if name == "/AGENTS.override.md" {
			return InstructionsPath
		}
		for _, mount := range accountMounts {
			if mount.legacy != "" && (name == mount.legacy || (mount.file == "" && pathIn(name, mount.legacy))) {
				return mount.path + strings.TrimPrefix(name, mount.legacy)
			}
		}
	}
	return path.Join(SpaceRoot, name)
}

func WorkspaceCwd(cwd, root string) string {
	if cwd == "" {
		return DefaultCwd
	}
	target, err := Resolve(cwd, "")
	if err != nil || target.Scheme != "local" {
		return cwd
	}
	target.Path = virtualPath(root, target.Path)
	return target.String()
}

func ResolveWorkspace(raw, cwd, root string) (Target, error) {
	target, err := resolveMount(raw, cwd, root)
	if err == nil && target.Scheme == "local" {
		target.Path = virtualPath(root, target.Path)
	}
	return target, err
}

// Resolve before mapping legacy absolute paths into the ordinary file library.
func resolveMount(raw, cwd, root string) (Target, error) {
	cwd = WorkspaceCwd(cwd, root)
	if !strings.Contains(raw, "://") && strings.HasPrefix(raw, "/") {
		name, err := blob.Clean(raw)
		if err != nil {
			return Target{}, err
		}
		if pathIn(name, MountRoot) {
			return Target{Scheme: "local", Path: name}, nil
		}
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
