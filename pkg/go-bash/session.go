package gobash

import (
	"encoding/json"
	"fmt"
	"strings"

	"mvdan.cc/sh/v3/expand"
	"mvdan.cc/sh/v3/interp"
	"mvdan.cc/sh/v3/syntax"
)

// ShellState carries live variables and shell functions between interactive
// commands. A snapshot stores function bodies as syntax, never as startup commands.
type ShellState struct {
	variables map[string]expand.Variable
	functions map[string]*syntax.Stmt
}

func (s *ShellState) Get(name string) expand.Variable { return s.variables[name] }

func (s *ShellState) Each(yield func(string, expand.Variable) bool) {
	for k, v := range s.variables {
		if !yield(k, v) {
			return
		}
	}
}

func (s *ShellState) apply(r *interp.Runner) {
	if s.variables != nil {
		r.Env = s
		r.Reset()
		r.Funcs = s.functions
	}
}

type shellSnapshot struct {
	Variables map[string]expand.Variable
	Functions map[string]string
}

func (s *ShellState) Snapshot() (json.RawMessage, error) {
	snapshot := shellSnapshot{Variables: s.variables, Functions: make(map[string]string, len(s.functions))}
	printer := syntax.NewPrinter()
	for name, body := range s.functions {
		var script strings.Builder
		if err := printer.Print(&script, body); err != nil {
			return nil, err
		}
		snapshot.Functions[name] = script.String()
	}
	return json.Marshal(snapshot)
}

func (s *ShellState) Restore(data json.RawMessage) error {
	var snapshot shellSnapshot
	if err := json.Unmarshal(data, &snapshot); err != nil {
		return err
	}
	functions := make(map[string]*syntax.Stmt, len(snapshot.Functions))
	for name, body := range snapshot.Functions {
		file, err := syntax.NewParser().Parse(strings.NewReader(body), name)
		if err != nil {
			return err
		}
		if len(file.Stmts) != 1 {
			return fmt.Errorf("invalid function body for %q", name)
		}
		functions[name] = file.Stmts[0]
	}
	s.variables, s.functions = snapshot.Variables, functions
	return nil
}
