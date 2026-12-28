package prompt

import (
	"slices"
	"strings"

	"clara/pkg/core"
	"clara/pkg/model"
)

// Fragment is host context, separate from the durable conversation.
// Kind identifies its content; Source and Scope describe provenance, not authority.
type Fragment struct {
	Kind      string            `json:"kind"`
	Source    string            `json:"source"`
	Scope     string            `json:"scope,omitempty"`
	Lifecycle string            `json:"lifecycle"`
	Role      model.MessageRole `json:"role"`
	Text      string            `json:"text,omitempty"`
	Revision  string            `json:"revision,omitempty"`
	Workflows string            `json:"workflows,omitempty"`
}

func (f Fragment) Message() model.Message {
	return renderChanges([]Change{{Fragment: f}}, "")[0]
}

// Instructions returns the base text and the capability policy separately.
func Instructions(config Config) (string, model.Message) {
	base := Base(config)
	policy := model.NewDeveloperMessage()
	for _, fragment := range Policy(config) {
		policy.Content = append(policy.Content, model.TextPart{Text: fragment.Text})
	}
	return base, policy
}

// Policy returns independently replaceable capability instructions below the base.
func Policy(config Config) []Fragment {
	config.Tools = config.ToolGroups.Filter(config.Tools)
	var fragments []Fragment
	add := func(kind, text string) {
		if text != "" {
			fragments = append(fragments, Fragment{Kind: kind, Source: "prompt", Lifecycle: "window", Role: model.MessageRoleDeveloper, Text: text})
		}
	}
	has := make(map[string]bool, len(config.Tools))
	for _, tool := range config.Tools {
		if tool != nil {
			has[tool.Info().Name] = true
		}
	}
	if config.ToolGroups.Enabled("codemode") && core.CodeModeAvailable(config.Tools) {
		body, custom := config.Overrides["codemode"]
		if !custom {
			body = core.CodeModeSection(config.Tools)
		}
		add("codemode", body)
	}
	stable, workflow := sections(config, has)
	if config.Mode == "" {
		stable = append(stable, workflow...)
	}
	for _, name := range stable {
		add(name, renderSection(name, config, has))
	}
	if config.Mode != "" {
		mode := config.Mode
		if !config.Subagent && strings.EqualFold(config.Role, "reviewer") {
			mode = "review"
		}
		var names []string
		for _, name := range workflow {
			if body := renderSection(name, config, has); body != "" {
				names = append(names, name)
				add("mode_workflow", "<mode_workflow name=\""+name+"\">\n"+body+"\n</mode_workflow>")
				fragments[len(fragments)-1].Scope = name
			}
		}
		active := strings.Join(names, ", ")
		notice := "Current mode: " + string(mode) + ". Only the host changes modes. Follow the latest mode and its instructions."
		if _, custom := config.Overrides[core.Swarm]; !custom && slices.Contains(names, core.Swarm) {
			notice += "\nSwarm delegation is active."
		}
		if active != "" {
			notice += "\nActive workflows: " + active + "."
		}
		add("collaboration_mode", "<collaboration_mode>\n"+notice+"\n</collaboration_mode>")
		fragments[len(fragments)-1].Workflows = active
		fragments[len(fragments)-1].Lifecycle = "input"
	}
	return fragments
}

// Assemble inserts the latest host snapshot before the active user turn.
// It never modifies the caller's history or persists context fragments.
func Assemble(history []model.Message, fragments []Fragment, policies ...model.Message) []model.Message {
	cut := ActiveTurn(history)
	out := slices.Clone(policies)
	out = append(out, history[:cut]...)
	for _, fragment := range fragments {
		if strings.TrimSpace(fragment.Text) != "" {
			out = append(out, fragment.Message())
		}
	}
	return append(out, history[cut:]...)
}

// ActiveTurn finds the most recent user submission or host-started turn, excluding steering,
// contextual messages and compaction handoffs. Unannotated user messages are
// treated conservatively as legacy submissions.
func ActiveTurn(history []model.Message) int {
	for i := len(history) - 1; i >= 0; i-- {
		message := history[i]
		if message.Role != model.MessageRoleUser {
			continue
		}
		if message.Metadata != nil {
			if message.Metadata.Kind == "user" || message.Metadata.Kind == "followup" || message.Metadata.Kind == model.MessageKindInternalTurn {
				return i
			}
			continue
		}
		if !isLegacyHandoff(message) {
			return i
		}
	}
	return 0
}

func isLegacyHandoff(message model.Message) bool {
	for _, part := range message.Content {
		if text, ok := model.AsMessagePart[model.TextPart](part); ok && strings.HasPrefix(text.Text, "Prior conversation handoff:\n") {
			return true
		}
	}
	return false
}
