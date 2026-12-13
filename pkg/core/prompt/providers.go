package prompt

import (
	"cmp"
	"context"
	"slices"
	"strings"

	"clara/pkg/model"
)

// ContextProvider owns one independently refreshed subset of the host state.
// Version may skip an expensive read when its source has not changed.
type ContextProvider struct {
	Role      model.MessageRole
	Lifecycle string
	Kinds     []string
	Version   func(context.Context) (string, error)
	Read      func(context.Context) ([]Fragment, error)
}

// InputSnapshot is captured with a delivered input, before that input is sent.
// Kinds are complete replacements. Other fragments update individual keys.
type InputSnapshot struct {
	Role      model.MessageRole `json:",omitempty"`
	At        int
	Kinds     []string   `json:",omitempty"`
	Fragments []Fragment `json:",omitempty"`
}

func (s InputSnapshot) replaces(f Fragment) bool {
	return (s.Role == "" || f.Role == s.Role) && slices.Contains(s.Kinds, f.Kind)
}

func (s InputSnapshot) Apply(previous []Fragment) []Fragment {
	next := make([]Fragment, 0, len(previous)+len(s.Fragments))
	updated := make(map[fragmentKey]bool, len(s.Fragments))
	for _, f := range s.Fragments {
		updated[key(f)] = true
	}
	for _, f := range previous {
		if !s.replaces(f) && !updated[key(f)] {
			next = append(next, f)
		}
	}
	for _, f := range s.Fragments {
		if strings.TrimSpace(f.Text) != "" {
			next = append(next, f)
		}
	}
	return next
}

// Collect evaluates only providers whose refresh boundary was reached. Empty
// reads withdraw the provider's previous fragments as a single revision.
func Collect(ctx context.Context, previous []Fragment, providers []ContextProvider, events ...string) ([]Fragment, error) {
	next := previous
	for _, p := range providers {
		if !slices.Contains(events, p.Lifecycle) {
			continue
		}
		revision := InputSnapshot{Role: p.Role, Kinds: p.Kinds}
		var version string
		if p.Version != nil && p.Lifecycle != "live" {
			var err error
			version, err = p.Version(ctx)
			if err != nil {
				return nil, err
			}
			if version != "" && slices.ContainsFunc(previous, func(f Fragment) bool {
				return revision.replaces(f) && f.Revision == version
			}) {
				continue
			}
		}
		fragments, err := p.Read(ctx)
		if err != nil {
			return nil, err
		}
		fragments = slices.Clone(fragments)
		for i := range fragments {
			fragments[i].Lifecycle = p.Lifecycle
			fragments[i].Revision = version
		}
		revision.Fragments = fragments
		next = revision.Apply(next)
	}
	return next, nil
}

// Group is shared by the assembler and the two inspection surfaces.
func Group(f Fragment) string {
	if f.Role == model.MessageRoleDeveloper {
		switch f.Kind {
		case "base", "agent_role", "context_instructions", "message_history", "communication_style":
			return "core"
		case "collaboration_mode", "mode_workflow", "workspace_updates", "memory_updates", "knowledge_updates", "review", "agent_identity", "identity":
			return "mode"
		}
		return "capabilities"
	}
	switch f.Kind {
	case "global_instructions", "workspace_instructions", "path_migration", "workspace":
		return "workspace"
	case "skills", "shared_skills", "knowledge_sources", "external_agents":
		return "resources"
	case "environment":
		return "environment"
	}
	return "task"
}

func rank(f Fragment) int {
	switch Group(f) {
	case "core":
		return 0
	case "capabilities":
		return 1
	case "mode":
		if f.Kind == "collaboration_mode" {
			return 3
		}
		return 2
	case "workspace":
		if f.Kind == "global_instructions" {
			return 4
		}
		return 5
	case "resources":
		return 6
	case "environment":
		return 7
	}
	if f.Kind == "account_memory_file" {
		return 9
	}
	return 8
}

func compareFragments(a, b Fragment) int {
	return cmp.Compare(rank(a), rank(b))
}
