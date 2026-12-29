package workspace_test

import (
	"errors"
	"io/fs"
	"testing"

	"clara/pkg/tool/fs/workspace"
)

func TestResolve(t *testing.T) {
	r := workspace.Resolver{}
	for _, tc := range []struct{ raw, cwd, want string }{
		{"dir/file", "", "local:///dir/file"},
		{"/root", "device://box/home", "device://box/root"},
		{"../a b", "container://box/home", "container://box/a%20b"},
		{"sftp://host/a/../part%23x", "local:///mnt", "sftp://host/part%23x"},
		{"ssh://host", "", "ssh://host/"},
	} {
		got, err := r.Resolve(tc.raw, tc.cwd)
		if err != nil || got.String() != tc.want {
			t.Errorf("Resolve(%q, %q) = %q, %v, want %q", tc.raw, tc.cwd, got, err, tc.want)
		}
	}
	for _, raw := range []string{"file:///path", "local://host/path", "ssh://user@host/path", "ssh://host:2222", "device:///path", "sftp://host/file?fragment", "container://id/#info"} {
		if _, err := r.Resolve(raw, ""); err == nil {
			t.Errorf("accepted %q", raw)
		}
	}
}

func TestPathValidation(t *testing.T) {
	r := workspace.Resolver{MaxPathBytes: 4}
	if got, err := r.Resolve("local:///%E8%A1%A8", ""); err != nil || got.Path != "/表" {
		t.Fatalf("decoded path at limit = %+v, %v", got, err)
	}
	for _, tc := range []struct {
		raw, cwd string
		want     error
	}{
		{"image://id", "", workspace.ErrImageReference},
		{"ssh://host/%2e%2e", "", fs.ErrPermission},
		{"../x", "", fs.ErrInvalid},
		{"x", "local:///表", fs.ErrInvalid},
		{"a", "ssh://host/long", fs.ErrInvalid},
		{"a\\b", "", fs.ErrInvalid},
		{"\x00", "", fs.ErrInvalid},
	} {
		if _, err := r.Resolve(tc.raw, tc.cwd); !errors.Is(err, tc.want) {
			t.Errorf("Resolve(%q, %q) = %v, want %v", tc.raw, tc.cwd, err, tc.want)
		}
	}
	if _, err := r.Clean("dir"); !errors.Is(err, fs.ErrInvalid) {
		t.Fatalf("relative Clean error = %v", err)
	}
}
