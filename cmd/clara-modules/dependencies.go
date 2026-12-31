package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
)

// Leave scripts and common dependencies under upstream control. A removed
// provider contributes nothing, even if it was in the previous package lock.
func (s *selection) packages(goModules bool) (map[string]string, error) {
	versions := map[string]string{}
	owners := map[string]string{}
	for _, id := range keys(s.Active) {
		m := s.Active[id]
		deps := m.Dependencies
		if goModules {
			deps = m.GoDependencies
		}
		for _, name := range keys(deps) {
			if version, ok := versions[name]; ok && version != deps[name] {
				return nil, conflict(name, owners[name]+"@"+version, m.Dir+"@"+deps[name])
			}
			versions[name], owners[name] = deps[name], m.Dir
		}
	}
	return versions, nil
}

func (s *selection) webPackages() (bool, error) {
	data, err := os.ReadFile("web/package.base.json")
	if err != nil {
		return false, err
	}
	raw, start, err := dependencyField(data)
	if err != nil {
		return false, err
	}
	deps, err := s.packages(false)
	if err != nil {
		return false, err
	}
	var common map[string]string
	if err = json.Unmarshal(raw, &common); err != nil {
		return false, fmt.Errorf("web/package.base.json dependencies: %w", err)
	}
	for name, v := range common {
		if old, found := deps[name]; found && old != v {
			return false, conflict(name, "web/package.base.json@"+v, "modules@"+old)
		}
		deps[name] = v
	}
	// Keep the order and formatting of the other package fields.
	merged, err := json.MarshalIndent(deps, "  ", "  ")
	if err != nil {
		return false, err
	}
	text := append(append(data[:start:start], merged...), data[start+len(raw):]...)
	old, _ := os.ReadFile("web/package.json")
	return !bytes.Equal(text, old), write("web/package.json", text)
}

func (s *selection) goPackages() error {
	deps, err := s.packages(true)
	if err != nil {
		return err
	}
	if len(deps) == 0 {
		return nil
	}
	data, err := exec.Command("go", "mod", "edit", "-json").Output()
	if err != nil {
		return err
	}
	var mod struct {
		Require []struct{ Path, Version string }
	}
	if err = json.Unmarshal(data, &mod); err != nil {
		return err
	}
	for _, r := range mod.Require {
		if deps[r.Path] == r.Version {
			delete(deps, r.Path)
		}
	}
	if len(deps) == 0 {
		return nil
	}
	args := []string{"mod", "edit"}
	for _, path := range keys(deps) {
		args = append(args, "-require="+path+"@"+deps[path])
	}
	if err := run(".", "go", args...); err != nil {
		return err
	}
	return run(".", "go", "mod", "download")
}

// Use the decoder offset so key order, whitespace and unrelated objects in the
// template are immaterial. Leave the rest of the file byte-for-byte intact.
func dependencyField(data []byte) (json.RawMessage, int, error) {
	d := json.NewDecoder(bytes.NewReader(data))
	if _, err := d.Token(); err != nil {
		return nil, 0, err
	}
	for d.More() {
		key, err := d.Token()
		if err != nil {
			return nil, 0, err
		}
		var raw json.RawMessage
		if err = d.Decode(&raw); err != nil {
			return nil, 0, err
		}
		if key == "dependencies" && json.Valid(data) {
			return raw, int(d.InputOffset()) - len(raw), nil
		}
	}
	return nil, 0, fmt.Errorf("web/package.base.json needs a dependencies object")
}
