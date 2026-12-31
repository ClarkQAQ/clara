package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

type module struct {
	ProtoFields      map[string][]protoField `json:"protoFields,omitempty"`
	SchemaExtensions map[string][]string     `json:"schemaExtensions,omitempty"`
	Tools            []string
	GoDependencies   map[string]string
	Tracks           []string
	ID               string                       `json:"id"`
	Dir              string                       `json:"-"`
	Replaces         string                       `json:"replaces,omitempty"`
	Requires         []string                     `json:"requires,omitempty"`
	Points           map[string]point             `json:"points,omitempty"`
	Provides         []binding                    `json:"provides,omitempty"`
	Routes           map[string]map[string]string `json:"routes,omitempty"`
	Dependencies     map[string]string            `json:"dependencies,omitempty"`
}
type point struct {
	Go    string
	Web   string
	Name  string
	Type  string
	Many  bool
	Lazy  bool
	Embed bool
}
type binding struct {
	Point   string
	Key     string
	From    string
	Symbol  string
	State   string
	Factory string
	Replace bool
	When    []string
}

func (b binding) target() string {
	if b.Key == "" {
		return b.Point
	}
	return b.Point + "/" + b.Key
}

type provider struct {
	*module
	binding
}
type selection struct {
	Active  map[string]*module
	Omitted map[string]string
	Values  map[string][]provider
	Routes  map[string]map[string]string
}

func keys[M ~map[string]V, V any](m M) []string { return slices.Sorted(maps.Keys(m)) }
func discover() ([]*module, error) {
	var all []*module
	for _, root := range []string{"modules", "custom"} {
		files, err := filepath.Glob(root + "/*/module.json")
		if err != nil {
			return nil, err
		}
		for _, path := range files {
			data, err := os.ReadFile(path)
			if err != nil {
				return nil, err
			}
			m := &module{Dir: filepath.ToSlash(filepath.Dir(path))}
			d := json.NewDecoder(bytes.NewReader(data))
			d.DisallowUnknownFields()
			if err = d.Decode(m); err != nil {
				return nil, fmt.Errorf("%s: %w", path, err)
			}
			if d.Decode(new(any)) != io.EOF || m.ID == "" {
				return nil, fmt.Errorf("%s: expected a single module with an id", path)
			}
			all = append(all, m)
		}
	}
	return all, nil
}
func conflict(target, a, b string) error {
	return fmt.Errorf("conflict at %s between %s and %s", target, a, b)
}

func resolve(all []*module) (*selection, error) {
	s := &selection{map[string]*module{}, map[string]string{}, map[string][]provider{}, map[string]map[string]string{}}
	replacements := map[string]*module{}
	for _, m := range all {
		index := s.Active
		if m.Replaces != "" {
			index = replacements
		}
		if old := index[m.ID]; old != nil {
			return nil, conflict(m.ID, old.Dir, m.Dir)
		}
		index[m.ID] = m
	}
	for _, id := range keys(replacements) {
		m := replacements[id]
		if old := s.Active[id]; old != nil {
			if old.Dir != m.Replaces {
				return nil, conflict(id, old.Dir, m.Dir)
			}
			s.Omitted[old.Dir] = "replaced by " + m.Dir
		}
		s.Active[id] = m
	}
	// A cycle is valid if all members are present. Propagate missing roots to a fixed point.
	for {
		count := len(s.Active)
		for _, id := range keys(s.Active) {
			m := s.Active[id]
			for _, dep := range m.Requires {
				if s.Active[dep] == nil {
					delete(s.Active, id)
					break
				}
			}
		}
		if count == len(s.Active) {
			break
		}
	}
	byID := map[string]*module{}
	for _, m := range all {
		if m.Replaces != "" || byID[m.ID] == nil {
			byID[m.ID] = m
		}
	}
	// Keep one complete path per missing root, even in a graph with shared cycles.
	explanation := func(m *module) string {
		seen := map[string]bool{}
		queue := [][]string{{m.ID}}
		var reasons []string
		for len(queue) > 0 {
			path := queue[0]
			queue = queue[1:]
			id := path[len(path)-1]
			if seen[id] || s.Active[id] != nil {
				continue
			}
			seen[id] = true
			if byID[id] == nil {
				reasons = append(reasons, strings.Join(path, " -> ")+" (missing)")
				continue
			}
			for _, dep := range byID[id].Requires {
				queue = append(queue, append(slices.Clone(path), dep))
			}
		}
		return strings.Join(reasons, "; ")
	}
	slots := map[string]point{}
	owners := map[string]string{}
	tools := map[string]string{}
	routes := map[string]string{}
	for _, m := range all {
		if s.Active[m.ID] != m {
			if s.Omitted[m.Dir] == "" {
				s.Omitted[m.Dir] = explanation(m)
			}
			continue
		}
		if s.Active["agent"] != nil {
			for _, name := range m.Tools {
				if old := tools[name]; old != "" {
					return nil, conflict("agent.tools/"+name, old, m.Dir)
				}
				tools[name] = m.Dir
			}
		}
		for _, k := range keys(m.Points) {
			p := m.Points[k]
			if old := owners[k]; old != "" {
				return nil, conflict(k, old, m.Dir)
			}
			if (p.Go == "") == (p.Web == "") || p.Name == "" || p.Go != "" && p.Type == "" {
				return nil, fmt.Errorf("%s: incomplete point %s", m.Dir, k)
			}
			if p.Embed && (p.Go == "" || !p.Many) {
				return nil, fmt.Errorf("%s: %s must embed keyed Go providers", m.Dir, k)
			}
			slots[k], owners[k] = p, m.Dir
		}
		for _, group := range keys(m.Routes) {
			if s.Routes[group] == nil {
				s.Routes[group] = map[string]string{}
			}
			for _, name := range keys(m.Routes[group]) {
				path := m.Routes[group][name]
				for _, k := range []string{group + "." + name, path} {
					if old := routes[k]; old != "" {
						return nil, conflict(k, old, m.Dir)
					}
					routes[k] = m.Dir
				}
				s.Routes[group][name] = path
			}
		}
	}
	defaults, overrides := map[string]provider{}, map[string]provider{}
	for _, id := range keys(s.Active) {
		m := s.Active[id]
		for _, b := range m.Provides {
			k := b.target()
			var unavailable []string
			for _, dep := range b.When {
				if s.Active[dep] == nil {
					reason := dep
					if dependency := byID[dep]; dependency != nil {
						reason = explanation(dependency)
					}
					unavailable = append(unavailable, reason)
				}
			}
			if len(unavailable) > 0 {
				s.Omitted[m.Dir+"#"+k] = "requires " + strings.Join(unavailable, "; ")
				continue
			}
			p, ok := slots[b.Point]
			if !ok {
				return nil, fmt.Errorf("%s: unknown point %s", m.Dir, b.Point)
			}
			if p.Many != (b.Key != "") || b.Symbol == "" || b.From == "" || (b.State != "" || b.Factory != "") && !p.Embed {
				return nil, fmt.Errorf("%s: invalid provider at %s", m.Dir, k)
			}
			index := defaults
			if b.Replace {
				index = overrides
			}
			if prev, ok := index[k]; ok {
				return nil, conflict(k, prev.Dir, m.Dir)
			}
			index[k] = provider{m, b}
		}
	}
	for _, k := range keys(overrides) {
		v := overrides[k]
		old, ok := defaults[k]
		if !ok {
			return nil, fmt.Errorf("%s: no provider to replace at %s", v.Dir, k)
		}
		s.Omitted[old.Dir+"#"+k] = "replaced by " + v.Dir
		defaults[k] = v
	}
	embedded := map[string]string{}
	for _, k := range keys(defaults) {
		v := defaults[k]
		if slots[v.Point].Embed {
			name := v.Point + "." + v.Symbol
			if prev := embedded[name]; prev != "" {
				return nil, conflict(name, prev, v.Dir)
			}
			embedded[name] = v.Dir
		}
		s.Values[v.Point] = append(s.Values[v.Point], v)
	}
	for _, goModules := range []bool{true, false} {
		if _, err := s.packages(goModules); err != nil {
			return nil, err
		}
	}
	return s, nil
}

func (s *selection) report(w io.Writer) {
	for _, id := range keys(s.Active) {
		m := s.Active[id]
		fmt.Fprintf(w, "%s [%s] requires %v\n", id, m.Dir, m.Requires)
		for _, msg := range keys(m.ProtoFields) {
			for _, field := range m.ProtoFields[msg] {
				fmt.Fprintf(w, "  Protobuf %s.%s = %d (%s)\n", msg, field.Name, field.Number, field.Type)
			}
		}
		for _, entity := range keys(m.SchemaExtensions) {
			fmt.Fprintf(w, "  Ent %s opens %v\n", entity, m.SchemaExtensions[entity])
		}
		for _, name := range keys(m.GoDependencies) {
			fmt.Fprintf(w, "  Go %s@%s\n", name, m.GoDependencies[name])
		}
		for _, name := range keys(m.Dependencies) {
			fmt.Fprintf(w, "  Web %s@%s\n", name, m.Dependencies[name])
		}
		for _, k := range keys(m.Points) {
			for _, v := range s.Values[k] {
				fmt.Fprintf(w, "  %s <- %s/%s.%s", v.target(), v.Dir, v.From, v.Symbol)
				if len(v.When) > 0 {
					fmt.Fprintf(w, " when %v", v.When)
				}
				fmt.Fprintln(w)
			}
		}
	}
	for _, k := range keys(s.Omitted) {
		fmt.Fprintf(w, "omit %s: %s\n", k, s.Omitted[k])
	}
}

func root() error {
	for {
		if _, err := os.Stat("go.mod"); err == nil {
			return nil
		}
		dir, err := os.Getwd()
		if err != nil {
			return err
		}
		if dir == filepath.Dir(dir) {
			return errors.New("run inside Clara")
		}
		if err = os.Chdir(".."); err != nil {
			return err
		}
	}
}
