package coding

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"path/filepath"
	"slices"
	"strings"

	session "clara/internal/selected/coding/code/store"
	"clara/internal/selected/settings/code"
	"clara/pkg/core"
	"clara/pkg/core/prompt"
	modelapi "clara/pkg/model"
	"clara/pkg/tool/plan"
)

func (p preparation) workdir(c *Conversation) Workspace {
	if p.workspace != nil {
		return *p.workspace
	}
	return c.Workspace
}

func (c *Conversation) requestTools(ctx context.Context, registered []modelapi.AgentTool, foreground, readOnly bool, profile setting.Model, options preparation) []modelapi.AgentTool {
	items := slices.Clone(registered)
	switch {
	case foreground:
		items = append(items, c.channels.Load().MCP(c.mcp.Tools())...)
	case readOnly:
		items = slices.DeleteFunc(items, func(item modelapi.AgentTool) bool {
			return authorizeReadOnlyTask(ctx, item.Info(), modelapi.ToolCall{}) != nil
		})
	}
	return options.task.PromptTools(c.configureTools(items, profile))
}

type requestPolicy struct {
	fragments []prompt.Fragment
	has       map[string]bool
}

func (c *Conversation) requestPolicy(mode prompt.Mode, role string, items []modelapi.AgentTool, foreground, readOnly bool, options preparation) requestPolicy {
	has := make(map[string]bool, len(items))
	for _, item := range items {
		has[item.Info().Name] = true
	}
	overrides := map[string]string{}
	if foreground && has["clara__subagent__spawn"] {
		overrides["subagents"] = prompt.Default("subagents") + `

During execution, general can implement changes. Explorers and reviewers may use shell to inspect files and run diagnostics. Plan allows delegated diagnostics. Set location:{folder:"..."} to change the child's directory.`
		if options.runtime != nil && core.UsesHighestEffort(options.runtime.Mode) {
			if levels := c.CurrentConfig().Models[c.Store.Meta().Model].SupportedReasoningLevels; len(levels) > 0 {
				overrides["subagents"] += "\nSubagent reasoning levels on the current model: " + jsonText(levels) + "."
			}
		}
		if c.external != nil {
			overrides["subagents"] += "\nConfigured external roles: " + strings.Join(slices.Sorted(maps.Keys(c.external.Agents)), ", ")
			overrides["subagents"] += `

For external_agents use tools.clara__subagent__spawn({name,role,task}). Omit model, reasoning, schema, context, location and tools for external roles.`
			if has["clara__subagent__list"] {
				overrides["subagents"] += " To resume, pass sessionId from tools.clara__subagent__list({role}) as resume_session_id with the same role."
			}
		}
	}
	config := prompt.Config{Mode: mode, Role: role, Subagent: !foreground, Approved: options.tracked != nil,
		Tools: items, Overrides: overrides, Parameters: &prompt.Parameters{Paths: "relative to cwd or native absolute paths"}}
	if options.runtime != nil {
		config.RuntimeMode = options.runtime.Mode
	}
	fragments := append(c.hostPolicies(role, readOnly, has), prompt.Policy(config)...)
	return requestPolicy{fragments: fragments, has: has}
}

// A live child update can change the working directory or grant skill discovery
// after its last input was captured.
func (p requestPolicy) workspaceChanged(previous []prompt.Fragment, workspace Workspace) bool {
	hadSkills := false
	for _, f := range previous {
		if f.Kind == "environment" && f.Source == "cwd" && f.Text != workspace.Cwd {
			return true
		}
		if f.Kind == "skills" {
			hadSkills = true
		}
	}
	return p.has["read"] && !hadSkills
}

// Refresh capabilities at each step without rereading rules pinned to earlier inputs.
func (p requestPolicy) refresh(previous []prompt.Fragment) []prompt.Fragment {
	fragments := slices.Clone(p.fragments)
	for _, f := range previous {
		if f.Role == modelapi.MessageRoleDeveloper && (f.Source == "prompt" || f.Source == "host") {
			continue
		}
		if f.Role == modelapi.MessageRoleUser && f.Lifecycle == "step" {
			continue
		}
		if f.Kind == "skills" && !p.has["read"] || f.Kind == "external_agents" && !p.has["clara__subagent__list"] {
			continue
		}
		fragments = append(fragments, f)
	}
	return fragments
}

func (c *Conversation) inputFragments(ctx context.Context, policy requestPolicy, options preparation) ([]prompt.Fragment, error) {
	workspace := options.workdir(c)
	fragments := slices.Clone(policy.fragments)
	if c.Store.Meta().LegacyPathContext {
		fragments = append(fragments, prompt.Fragment{Kind: "path_migration", Source: "host", Lifecycle: "session", Role: modelapi.MessageRoleUser, Text: "Older transcript entries used /foo to mean a file under " + c.Workspace.Root + ". That old virtual mapping no longer applies. Re-resolve the target and read it again before editing; old snapshots are invalid. New calls use native host paths."})
	}
	if policy.has["clara__subagent__list"] && policy.has["clara__subagent__spawn"] && len(c.Host.Config.ACP) > 0 {
		names := slices.Sorted(maps.Keys(c.Host.Config.ACP))
		fragments = append(fragments, prompt.Fragment{Kind: "external_agents", Source: "host configuration", Lifecycle: "input", Role: modelapi.MessageRoleUser, Text: jsonText(names)})
	}

	if options.assignment != nil {
		fragments = append(fragments, *options.assignment)
	}
	providers := []prompt.ContextProvider{
		{Lifecycle: "input", Kinds: []string{"global_instructions", "workspace_instructions"}, Read: func(ctx context.Context) ([]prompt.Fragment, error) {
			return workspace.instructionFragments(ctx, c.Host.Config.Home)
		}},
		{Lifecycle: "input", Read: func(context.Context) ([]prompt.Fragment, error) {
			return c.inputClock(), nil
		}},
		{Lifecycle: "input", Read: func(ctx context.Context) ([]prompt.Fragment, error) {
			if !policy.has["read"] {
				return nil, nil
			}
			skills, err := workspace.skills(ctx, c.Host.Config.Home)
			if err != nil || len(skills) == 0 {
				return nil, err
			}
			var catalog strings.Builder
			for _, skill := range skills {
				fmt.Fprintf(&catalog, "- %s: %s (read %s)\n", skill.Name, skill.Description, filepath.Join(skill.Source, "SKILL.md"))
			}
			return []prompt.Fragment{{Kind: "skills", Source: "skill discovery", Scope: workspace.Cwd, Role: modelapi.MessageRoleUser, Text: catalog.String()}}, nil
		}},
	}
	return prompt.Collect(ctx, fragments, providers, "input")
}

func (c *Conversation) captureInput(mode prompt.Mode, role string, model modelapi.LanguageModel, registered []modelapi.AgentTool, foreground bool, options preparation) func(context.Context, modelapi.Message) (json.RawMessage, error) {
	return func(ctx context.Context, _ modelapi.Message) (json.RawMessage, error) {
		selected := mode
		if !foreground && plan.InMode(ctx) {
			selected = prompt.Plan
		}
		readOnly := readOnlyRole(role) && (foreground || selected != prompt.Plan)
		items := c.requestTools(ctx, registered, foreground, readOnly, profileOf(model), options)
		policy := c.requestPolicy(selected, role, items, foreground, readOnly, options)
		fragments, err := c.inputFragments(ctx, policy, options)
		if err != nil {
			return nil, err
		}
		return json.Marshal(fragments)
	}
}

func decodeInputSnapshots(items []core.InputSnapshot) ([]prompt.InputSnapshot, error) {
	inputs := make([]prompt.InputSnapshot, len(items))
	for i, item := range items {
		inputs[i] = prompt.InputSnapshot{At: item.At, Kinds: []string{"global_instructions", "workspace_instructions", "skills", "external_agents", "mode_workflow"}}
		if err := json.Unmarshal(item.Data, &inputs[i].Fragments); err != nil {
			return nil, err
		}
	}
	return inputs, nil
}

func (options preparation) withApprovedPlan(history []modelapi.Message, fragments []prompt.Fragment) []prompt.Fragment {
	tracked := options.tracked
	if tracked == nil || tracked.document == "" || slices.ContainsFunc(fragments, func(f prompt.Fragment) bool { return f.Kind == "approved_plan" }) {
		return fragments
	}
	for _, msg := range history {
		if msg.Role == modelapi.MessageRoleUser && strings.Contains(session.Text(msg), tracked.document) {
			return fragments
		}
	}
	return append(slices.Clone(fragments), prompt.Fragment{Kind: "approved_plan", Source: tracked.Plan.ID, Lifecycle: "step", Role: modelapi.MessageRoleUser, Text: tracked.document})
}
