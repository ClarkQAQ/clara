package paths

import "strings"

const (
	prefix    = "/.clara-devices/"
	LocalRoot = prefix + "@local"
	desktop   = "@device-"
)

// A canonical file path stays bound to its original endpoint across cwd changes.
func Mount(scheme, alias, name string) string {
	switch scheme {
	case "local":
		alias = "@local"
	case "device":
		alias = desktop + alias
	}
	return strings.TrimSuffix(prefix+alias+name, "/")
}

func Mounted(name string) (Target, bool) {
	tail, ok := strings.CutPrefix(name, prefix)
	if !ok {
		return Target{}, false
	}
	alias, rel, _ := strings.Cut(tail, "/")
	t := Target{Scheme: "sftp", Alias: alias, Path: "/" + rel}
	if alias == "@local" {
		t.Scheme, t.Alias = "local", ""
	} else if id, ok := strings.CutPrefix(alias, desktop); ok {
		t.Scheme, t.Alias = "device", id
	}
	return t, true
}
