package paths

import (
	"strings"

	"clara/pkg/tool/fs/workspace"
)

const (
	prefix    = "/.clara-devices/"
	LocalRoot = prefix + "@local"
	container = "@container-"
	desktop   = "@device-"
)

// A canonical file path stays bound to its original endpoint across cwd changes.
func Mount(scheme, alias, name string) string {
	switch scheme {
	case "local":
		alias = "@local"
	case "container":
		alias = container + alias
	case "device":
		alias = desktop + alias
	}
	return strings.TrimSuffix(prefix+alias+name, "/")
}

func Mounted(name string) (workspace.Target, bool) {
	tail, ok := strings.CutPrefix(name, prefix)
	if !ok {
		return workspace.Target{}, false
	}
	alias, rel, _ := strings.Cut(tail, "/")
	t := workspace.Target{Scheme: "sftp", Alias: alias, Path: "/" + rel}
	if alias == "@local" {
		t.Scheme, t.Alias = "local", ""
	} else if id, ok := strings.CutPrefix(alias, container); ok {
		t.Scheme, t.Alias = "container", id
	} else if id, ok := strings.CutPrefix(alias, desktop); ok {
		t.Scheme, t.Alias = "device", id
	}
	return t, true
}
