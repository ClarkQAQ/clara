package agentfs

import (
	"fmt"
	"net/url"
	"path"
	"strings"

	"clara-cloud/internal/blob"
)

type Target struct {
	Scheme string
	Alias  string
	Path   string
}

func ProjectRoot(project string) string {
	return path.Join("/.agents/projects", project)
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
	case "ssh", "sftp":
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
