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

func (c *Conversation) requestTools(registered []modelapi.AgentTool, foreground, readOnly bool, profile setting.Model) []modelapi.AgentTool {
	items := slices.Clone(registered)
	if profile.Images() {
		items = append(items, c.imageTool(profile))
	}
	for _, reader := range skillReaders(mount.New(), nil, nil) {
		items = append(items, skillReader{reader, c.Workspace, c.Host.Config.Home})
	}
	if foreground && !readOnly {
		items = append(items, c.mcp.Tools()...)
	}
	if foreground && readOnly {
		items = append(items, c.Workspace.reviewTool())
		items = toolapi.PlanTools(items)
	}
	return c.configureTools(items, profile)
}

func (c *Conversation) inputFragments(ctx context.Context, mode prompt.Mode, role string, items []modelapi.AgentTool, foreground, readOnly bool, options preparation) ([]prompt.Fragment, error) {
	overrides := map[string]string{}
	overrides["tasks"] = prompt.Default("tasks") + `

Clara built-in roles are general, explorer and reviewer. In Plan Mode they inherit the parent's planning instructions and can use Shell and SSH to investigate. During execution, general can implement changes and run commands. The explorer and reviewer are read-only and cannot run Shell commands. Configured external ACP roles are listed separately when available. Do not invent roles such as worker or planner.

A minimal read-only delegation is spawn_agent {"task_name":"repo_survey","role":"explorer","message":"Inspect go.mod and the top-level directories using file tools. Do not modify files. Report the module name and directory responsibilities with supporting paths."}. Save the returned id and continue work outside the child's assignment. Only call wait_agent {"target":"<returned id>","timeout_ms":10000} when you need the pending result. Replace the placeholder with the saved id.`
	overrides["workspace_rules"] = prompt.Default("workspace_rules") + "\nClara Code already injects global instructions and current-directory project rules. fs_instructions queries project files only; no project instructions does not mean no global instructions. For new files, query the destination path before writing."
	if role == "reviewer" && foreground {
		overrides["review"] = prompt.Default("review") + "\nCall review_changes to inspect staged, unstaged and untracked changes. " +
			"Read untracked text with the read tool. Report actionable findings with file and line locations, or state that none were found."
	}
	config := prompt.Config{Mode: mode, Role: role, Subagent: !foreground, Approved: options.tracked != nil,
		Tools: items, Overrides: overrides, Parameters: c.promptParameters()}
	if options.runtime != nil {
		config.RuntimeMode = options.runtime.Mode
	}
	fragments := append(c.hostPolicies(role, foreground, readOnly), prompt.Policy(config)...)
	if c.Store.Meta().LegacyPathContext {
		fragments = append(fragments, prompt.Fragment{Kind: "path_migration", Source: "host", Lifecycle: "session", Role: modelapi.MessageRoleUser, Text: "Older transcript entries used /foo to mean a file under " + c.Workspace.Root + ". That old virtual mapping no longer applies. Re-resolve the target and read it again before editing; old snapshots are invalid. New calls use native host paths."})
	}
	if foreground && !readOnly && len(c.Host.Config.ACP) > 0 {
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
			return c.Workspace.instructionFragments(ctx, c.Host.Config.Home)
		}},
		{Lifecycle: "input", Read: func(context.Context) ([]prompt.Fragment, error) {
			return c.inputClock(), nil
		}},
		{Lifecycle: "input", Read: func(ctx context.Context) ([]prompt.Fragment, error) {
			skills, err := c.Skills(ctx)
			if err != nil || len(skills) == 0 {
				return nil, err
			}
			var catalog strings.Builder
			for _, skill := range skills {
				fmt.Fprintf(&catalog, "- %s: %s (source: %s)\n", skill.Name, skill.Description, skill.Source)
			}
			return []prompt.Fragment{{Kind: "skills", Source: "skill discovery", Scope: c.Workspace.Cwd, Role: modelapi.MessageRoleUser, Text: catalog.String()}}, nil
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
		items := c.requestTools(registered, foreground, readOnly, profileOf(model))
		fragments, err := c.inputFragments(ctx, selected, role, items, foreground, readOnly, options)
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
