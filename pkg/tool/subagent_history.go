package tool

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"io"
	"slices"

	"clara/pkg/model"
	"clara/pkg/util/errs"
)

// The parent saves changed conversations with the corresponding model step.
// Workers are built lazily on the next send, with the current host capabilities.
type savedSubagent struct {
	Info      TaskInfo             `json:"info"`
	Reasoning string               `json:"reasoning,omitempty"`
	Choice    *subagentModelChoice `json:"choice,omitempty"`
	Selectors []string             `json:"selectors"`
	Messages  []model.Message      `json:"messages,omitempty"`
}

// A snapshot travels through the script journal and later parent checkpoints.
// Compress it once, while it is dirty. Older snapshots contain plain JSON.
func (state savedSubagent) encode() ([]byte, error) {
	var body bytes.Buffer
	writer, err := gzip.NewWriterLevel(&body, gzip.BestSpeed)
	if err != nil {
		return nil, err
	}
	if err := json.NewEncoder(writer).Encode(state); err != nil {
		return nil, err
	}
	if err := writer.Close(); err != nil {
		return nil, err
	}
	return body.Bytes(), nil
}

func (state *savedSubagent) decode(raw []byte) error {
	if bytes.HasPrefix(raw, []byte{0x1f, 0x8b}) {
		reader, err := gzip.NewReader(bytes.NewReader(raw))
		if err != nil {
			return err
		}
		defer reader.Close()
		raw, err = io.ReadAll(reader)
		if err != nil {
			return err
		}
	}
	return json.Unmarshal(raw, state)
}

func (s *TaskScope) CheckpointSubagents() (map[string][]byte, error) {
	if s == nil {
		return nil, nil
	}
	m := s.manager
	m.mu.Lock()
	defer m.mu.Unlock()
	var snapshots map[string][]byte
	for id, e := range m.tasks {
		if e.parent != s.id || !e.dirty || e.spec.script == nil {
			continue
		}
		state := savedSubagent{Info: e.info, Choice: e.info.choice, Reasoning: e.spec.Reasoning, Selectors: e.spec.script.tools, Messages: e.history}
		raw, err := state.encode()
		if err != nil {
			return nil, err
		}
		if snapshots == nil {
			snapshots = make(map[string][]byte)
		}
		snapshots[id] = raw
	}
	for id := range snapshots {
		m.tasks[id].dirty = false
	}
	return snapshots, nil
}

func (s *TaskScope) RestoreSubagents(snapshots map[string][]byte) error {
	if s == nil || len(snapshots) == 0 {
		return nil
	}
	m := s.manager
	m.mu.Lock()
	defer m.mu.Unlock()
	for id, raw := range snapshots {
		if m.tasks[id] != nil {
			continue
		}
		var state savedSubagent
		if err := state.decode(raw); err != nil {
			return err
		}
		info := state.Info
		if info.ID != id || id == "" || info.Name == "" {
			return errors.New("invalid subagent checkpoint")
		}
		if subagentState(info) == "working" {
			info.Status, info.Error = "cancelled", "The worker stopped before recording its answer."
		}
		info.choice, info.inherited = state.Choice, state.Selectors == nil
		info.Tools = slices.DeleteFunc(append([]string{}, info.Tools...), func(name string) bool { return name == "reply" })
		spec := TaskSpec{Name: info.Name, Role: info.Role, Location: info.Location, Acceptance: info.Acceptance, script: &subagentSpec{tools: state.Selectors}}
		if state.Choice != nil {
			spec.Model, spec.Reasoning, spec.script.provider = state.Choice.Model, state.Reasoning, state.Choice.Provider
		}
		done := make(chan struct{})
		close(done)
		m.tasks[id] = &taskEntry{parent: s.id, info: info, spec: spec, history: state.Messages, done: done}
	}
	return nil
}

func (s *TaskScope) resumeSubagent(ctx context.Context, entry *taskEntry, message string) error {
	entry.inputMu.Lock()
	defer entry.inputMu.Unlock()
	s.manager.mu.Lock()
	if s.manager.tasks[entry.info.ID] != entry {
		s.manager.mu.Unlock()
		return errs.ErrConflict
	}
	spec := entry.spec
	s.manager.mu.Unlock()
	spec.Message = message
	_, err := s.spawn(ctx, spec, entry)
	return err
}
