// Package workspace resolves logical file URIs for local and remote workspaces.
package workspace

import (
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"path"
	"strings"
)

type Target struct {
	Scheme string
	Alias  string
	Path   string
}

// Resolver applies the host's optional byte limit to decoded paths before cleaning.
type Resolver struct {
	MaxPathBytes int
}

var ErrImageReference = errors.New("image URI is not a workspace path")

// Clean normalizes absolute slash paths and rejects traversal above the root.
func (r Resolver) Clean(name string) (string, error) {
	if !strings.HasPrefix(name, "/") || strings.ContainsAny(name, "\x00\\") || (r.MaxPathBytes > 0 && len(name) > r.MaxPathBytes) {
		return "", fs.ErrInvalid
	}
	var depth int
	for part := range strings.SplitSeq(name, "/") {
		switch part {
		case "", ".":
		case "..":
			depth--
			if depth < 0 {
				return "", fs.ErrPermission
			}
		default:
			depth++
		}
	}
	return path.Clean(name), nil
}

// Resolve inherits the working directory's scheme and alias for unqualified paths.
func (r Resolver) Resolve(raw, cwd string) (Target, error) {
	if !strings.Contains(raw, "://") {
		if cwd == "" {
			cwd = "local:///"
		}
		base, err := r.Resolve(cwd, "")
		if err != nil {
			return Target{}, err
		}
		if strings.HasPrefix(raw, "/") {
			base.Path = raw
		} else {
			base.Path = strings.TrimSuffix(base.Path, "/") + "/" + raw
		}
		base.Path, err = r.Clean(base.Path)
		return base, err
	}
	value, err := url.Parse(raw)
	if err != nil || value.User != nil || value.RawQuery != "" || value.Fragment != "" || value.ForceQuery || value.Opaque != "" {
		return Target{}, fmt.Errorf("invalid workspace URI")
	}
	switch value.Scheme {
	case "image":
		return Target{}, ErrImageReference
	case "local":
		if value.Host != "" {
			return Target{}, fmt.Errorf("local URI must use local:///path")
		}
	case "ssh", "sftp", "device", "container":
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
	name, err = r.Clean(name)
	return Target{Scheme: value.Scheme, Alias: value.Host, Path: name}, err
}

func (t Target) String() string {
	return (&url.URL{Scheme: t.Scheme, Host: t.Alias, Path: t.Path, OmitHost: false}).String()
}
