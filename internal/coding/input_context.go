package coding

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"clara/internal/setting"
	session "clara/internal/store/code"
	"clara/pkg/core"
	"clara/pkg/core/prompt"
	modelapi "clara/pkg/model"
	toolapi "clara/pkg/tool"
	"clara/pkg/tool/fs/mount"
)

func (p preparation) workdir(c *Conversation) Workspace {
	if p.workspace != nil {
		return *p.workspace
	}
	return c.Workspace
}

func (c *Conversation) requestTools(ctx context.Context, registered []modelapi.AgentTool, foreground, readOnly bool, profile setting.Model, options preparation) []modelapi.AgentTool {
	workspace := options.workdir(c)
	items := slices.Clone(registered)
	if profile.Images() {
		items = append(items, c.imageTool(profile, workspace))
	}
	for _, reader := range skillReaders(mount.New(), nil, nil) {
		items = append(items, skillReader{reader, workspace, c.Host.Config.Home})
	}
	switch {
	case foreground && readOnly:
		items = append(items, workspace.reviewTool())
		items = toolapi.PlanTools(items)
	case foreground:
		items = append(items, c.mcp.Tools()...)
	case readOnly:
		items = slices.DeleteFunc(items, func(item modelapi.AgentTool) bool {
			return authorizeReadOnlyTask(ctx, item.Info(), modelapi.ToolCall{}) != nil
		})
	}
	return options.groups.Filter(options.task.PromptTools(c.configureTools(items, profile)))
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

During execution, general can implement changes. The explorer and reviewer roles are read-only. Plan allows delegated diagnostics. Set location:{folder:"..."} to change the child's directory.`
		if options.runtime != nil && core.UsesHighestEffort(options.runtime.Mode) {
			if levels := c.CurrentConfig().Models[c.Store.Meta().Model].SupportedReasoningLevels; len(levels) > 0 {
				overrides["subagents"] += "\nSubagent reasoning levels on the current model: " + jsonText(levels) + "."
			}
		}
		if has["list_acp_sessions"] {
			overrides["subagents"] += `

For external_agents only, call tools.spawn_agent({task_name,role,message}) without model, reasoning or history overrides. To resume, pass sessionId from tools.list_acp_sessions({role}) as resume_session_id with the same role. Use the task ID with tools.wait_agent or tools.followup_task.`
		}
	}
	if foreground && has["review_changes"] {
		overrides["review"] = prompt.Default("review") + `
Inspect staged, unstaged and untracked files with tools.review_changes({kind}). Follow offsets. Use read for untracked text.`
	}
	config := prompt.Config{Mode: mode, Role: role, Subagent: !foreground, Approved: options.tracked != nil,
		ToolGroups: options.groups, Tools: items, Overrides: overrides, Parameters: &prompt.Parameters{Paths: "relative to cwd or native absolute paths"}}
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
		if f.Kind == "skills" && f.Source == "prompt" {
			hadSkills = true
		}
	}
	return p.has["read_skill"] && !hadSkills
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
		if f.Kind == "skills" && !p.has["read_skill"] || f.Kind == "external_agents" && !p.has["list_acp_sessions"] {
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
	if policy.has["list_acp_sessions"] && policy.has["spawn_agent"] && len(c.Host.Config.ACP) > 0 {
		names := make([]string, 0, len(c.Host.Config.ACP))
		for name := range c.Host.Config.ACP {
			names = append(names, name)
		}
		slices.Sort(names)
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
			if !policy.has["read_skill"] {
				return nil, nil
			}
			skills, _, err := workspace.skills(ctx, c.Host.Config.Home)
			if err != nil || len(skills) == 0 {
				return nil, err
			}
			var catalog strings.Builder
			for _, skill := range skills {
				fmt.Fprintf(&catalog, "- %s: %s (source: %s)\n", skill.Name, skill.Description, skill.Source)
			}
			return []prompt.Fragment{{Kind: "skills", Source: "skill discovery", Scope: workspace.Cwd, Role: modelapi.MessageRoleUser, Text: catalog.String()}}, nil
		}},
	}
	return prompt.Collect(ctx, fragments, providers, "input")
}

func (c *Conversation) captureInput(mode prompt.Mode, role string, model modelapi.LanguageModel, registered []modelapi.AgentTool, foreground bool, options preparation) func(context.Context, modelapi.Message) (json.RawMessage, error) {
	return func(ctx context.Context, _ modelapi.Message) (json.RawMessage, error) {
		selected := mode
		if !foreground && toolapi.InPlanMode(ctx) {
			selected = prompt.Plan
		}
		readOnly := readOnlyRole(role) && (foreground || selected != prompt.Plan)
		options := options
		groups, err := c.effectiveGroups(role)
		if err != nil {
			return nil, err
		}
		options.groups = groups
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
		inputs[i] = prompt.InputSnapshot{At: item.At, Kinds: []string{"global_instructions", "workspace_instructions", "skills", "external_agents", "mode_workflow", "review"}}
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
