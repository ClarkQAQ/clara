package main

import (
	"bytes"
	"fmt"
	"io"
	"os/exec"
	"strings"
)

type change struct {
	status, old, path string
}

func gitOutput(args ...string) (string, error) {
	b, err := exec.Command("git", args...).Output()
	if e, ok := err.(*exec.ExitError); ok {
		return "", fmt.Errorf("git %s: %s", args[0], e.Stderr)
	}
	return string(b), err
}

func changes(data string) ([]change, error) {
	var out []change
	parts := strings.Split(strings.TrimSuffix(data, "\x00"), "\x00")
	if data == "" {
		return nil, nil
	}
	for len(parts) > 0 {
		if len(parts) < 2 {
			return nil, fmt.Errorf("incomplete git diff")
		}
		c := change{parts[0], parts[1], parts[1]}
		parts = parts[2:]
		if strings.HasPrefix(c.status, "R") || strings.HasPrefix(c.status, "C") {
			if len(parts) == 0 {
				return nil, fmt.Errorf("missing destination for %s", c.old)
			}
			c.path, parts = parts[0], parts[1:]
		}
		out = append(out, c)
	}
	return out, nil
}

func reviewFiles(w io.Writer, all []*module, upstream, local []change) {
	watched := map[string][]string{}
	for _, m := range all {
		if m.Replaces != "" {
			watched[m.Replaces] = append(watched[m.Replaces], m.Dir)
		}
		for _, path := range m.Tracks {
			path = strings.TrimSuffix(path, "/")
			watched[path] = append(watched[path], m.Dir)
		}
	}
	touched := map[string]bool{}
	for _, c := range local {
		touched[c.old], touched[c.path] = true, true
	}
	for _, c := range upstream {
		var reasons []string
		if touched[c.old] || touched[c.path] {
			reasons = append(reasons, "changed downstream")
		}
		for _, path := range keys(watched) {
			if c.old == path || c.path == path || strings.HasPrefix(c.old, path+"/") || strings.HasPrefix(c.path, path+"/") {
				reasons = append(reasons, "tracked by "+strings.Join(watched[path], ", "))
			}
		}
		if len(reasons) == 0 {
			continue
		}
		name := c.old
		if c.old != c.path {
			name += " -> " + c.path
		}
		fmt.Fprintf(w, "%s %s [%s]\n", c.status, name, strings.Join(reasons, ", "))
	}
}

// Compare against the revision actually integrated, which can differ from the
// merge base after a squash, rebase or a manual port. Never change the index.
func review(w io.Writer, all []*module, base, target string) error {
	var refs []string
	for _, ref := range []string{base, target, "HEAD"} {
		hash, err := gitOutput("rev-parse", "--verify", ref+"^{commit}")
		if err != nil {
			return err
		}
		refs = append(refs, strings.TrimSpace(hash))
	}
	common, err := gitOutput("merge-base", refs[1], refs[2])
	if err != nil {
		return err
	}
	fmt.Fprintf(w, "integrated %s\ntarget %s\nhead %s\nmerge-base %s\n", refs[0], refs[1], refs[2], strings.TrimSpace(common))
	diffs := func(revs ...string) ([]change, error) {
		out, err := gitOutput(append(append([]string{"diff", "--name-status", "-z", "-M"}, revs...), "--")...)
		if err != nil {
			return nil, err
		}
		return changes(out)
	}
	up, err := diffs(refs[0], refs[1])
	if err != nil {
		return err
	}
	local, err := diffs(refs[0])
	if err != nil {
		return err
	}
	extra, err := gitOutput("ls-files", "--others", "--exclude-standard", "-z")
	if err != nil {
		return err
	}
	for _, p := range bytes.Split([]byte(extra), []byte{0}) {
		if len(p) > 0 {
			local = append(local, change{"?", string(p), string(p)})
		}
	}
	reviewFiles(w, all, up, local)
	return nil
}
