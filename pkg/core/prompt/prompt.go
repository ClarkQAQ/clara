// Package prompt composes optional, replaceable instructions for a host.
package prompt

import (
	"context"
	"embed"
	"fmt"
	"slices"
	"strings"
	"text/template"

	"clara/pkg/core"
	"clara/pkg/model"
)

//go:embed *.md
var templates embed.FS

type Mode string

const (
	Execute Mode = "execute"
	Plan    Mode = "plan"
)

type Config struct {
	Identity string // Product name in the default base, e.g. Clara Code.

	RuntimeMode string
	Mode        Mode
	Subagent    bool
	Approved    bool
	Role        string
	Tools       []core.AgentTool
	Overrides   map[string]string
	Parameters  *Parameters
	Compact     *Compactor
}

// Parameters describe the host's actual tool semantics.
type Parameters struct {
	PlanInterface string
	ExternalTools bool // A remote agent supplies its own tool catalog.
	OmitSSH       bool
	Paths         string
	ExamplePath   string
}

func (config Config) parameters() Parameters {
	p := Parameters{Paths: "logical workspace paths", ExamplePath: "/main.go"}
	if config.Parameters != nil {
		p = *config.Parameters
	}
	if p.PlanInterface == "" {
		p.PlanInterface = "terminal"
	}
	return p
}

func render(name string, config Config) string {
	return renderSection(name, config, nil)
}

func renderSection(name string, config Config, tools map[string]bool) string {
	if body, ok := config.Overrides[name]; ok {
		return body
	}
	var out strings.Builder
	t := template.Must(template.New(name).Parse(templateText(name)))
	identity := config.Identity
	if identity == "" {
		identity = "Clara Code"
	}
	data := struct {
		Parameters
		Identity string

		Has map[string]bool
	}{config.parameters(), identity, tools}
	if err := t.Execute(&out, data); err != nil {
		panic(err)
	}
	return strings.TrimSpace(out.String())
}

func Default(name string) string {
	return render(name, Config{})
}

func templateText(name string) string {
	body, _ := templates.ReadFile(name + ".md")
	return strings.TrimSpace(string(body))
}

// Base returns the fixed instructions for this role, outside the window journal.
func Base(config Config) string {
	if base, ok := config.Overrides["base"]; ok {
		return base
	}
	if config.Subagent {
		return render("subagent", config)
	}
	return render("base", config)
}

// WithModelInstructions builds a request-only developer prefix outside the window journal.
func WithModelInstructions(base, allRequests, agent string) string {
	if strings.TrimSpace(allRequests) == "" && strings.TrimSpace(agent) == "" {
		return base
	}
	var parts []string
	for _, text := range []string{allRequests, base, agent} {
		if strings.TrimSpace(text) != "" {
			parts = append(parts, text)
		}
	}
	return strings.Join(parts, "\n\n")
}

// System renders the base and current policy for a single request.
func System(config Config) string {
	var out []string
	if base := Base(config); base != "" {
		out = append(out, base)
	}
	for _, fragment := range Policy(config) {
		out = append(out, fragment.Text)
	}
	return strings.Join(out, "\n\n")
}

func sections(config Config, has map[string]bool) (stable, workflow []string) {
	if has["read"] {
		stable = append(stable, "workspace_rules", "skills")
	}
	if has["shell"] {
		stable = append(stable, "commands")
	}
	if has["clara__terminal__open"] {
		stable = append(stable, "terminals")
	}
	if !config.Subagent && has["clara__subagent__spawn"] {
		stable = append(stable, "subagents")
	} else if config.Subagent && has["clara__subagent__send"] {
		stable = append(stable, "child_messages")
	}
	if strings.EqualFold(config.Role, "reviewer") {
		stable = append(stable, "review")
		if !config.Subagent {
			return stable, nil
		}
	}
	if !config.Subagent && core.UsesHighestEffort(config.RuntimeMode) {
		if has["clara__subagent__spawn"] {
			workflow = append(workflow, core.Swarm)
		}
		if config.RuntimeMode == core.Persistent {
			workflow = append(workflow, core.Persistent)
		}
	}
	if !config.Subagent && (has["clara__question__ask"] || has["clara__question__ask_async"]) {
		workflow = append(workflow, "questions")
	}
	if config.Mode == Plan {
		workflow = append(workflow, "exploration")
		if config.Subagent {
			return stable, append(workflow, "plan_child")
		}
		return stable, append(workflow, "plan")
	}
	if (has["read"] || has["shell"]) && (!config.Subagent || has["edit"]) {
		workflow = append(workflow, "coding")
	}
	if has["edit"] || has["write"] {
		workflow = append(workflow, "editing")
	}
	if !config.Subagent && has["clara__plan__update"] && !config.Approved {
		workflow = append(workflow, "checklist")
	}
	if !config.Subagent && config.Approved && has["clara__plan__update"] {
		workflow = append(workflow, "approved_plan")
	}
	return stable, workflow
}

// Context adds current host state after the transcript.
type Context struct {
	Workspace string
	Rules     string
	Plan      string
	Goal      string
	Tasks     string
}

func (state Context) Message() model.Message {
	var out strings.Builder
	out.WriteString("# Current workspace state\n")
	for _, item := range []struct{ label, text string }{
		{"Workspace", state.Workspace}, {"Workspace instructions", state.Rules},
		{"Execution checklist", state.Plan}, {"Goal", state.Goal}, {"Child tasks", state.Tasks},
	} {
		if item.text != "" {
			fmt.Fprintf(&out, "\n## %s\n%s\n", item.label, item.text)
		}
	}
	return model.NewUserMessage(out.String())
}

// Fragments keeps workspace instructions and the independently changing task
// fields separate, even for hosts using the original Context callback.
func (state Context) Fragments() []Fragment {
	return []Fragment{
		{Kind: "workspace_instructions", Source: "host", Scope: state.Workspace, Lifecycle: "input", Role: model.MessageRoleUser, Text: state.Rules},
		{Kind: "environment", Source: "cwd", Lifecycle: "step", Role: model.MessageRoleUser, Text: state.Workspace},
		{Kind: "plan", Source: "host", Lifecycle: "step", Role: model.MessageRoleUser, Text: state.Plan},
		{Kind: "goal", Source: "host", Lifecycle: "step", Role: model.MessageRoleUser, Text: state.Goal},
		{Kind: "tasks", Source: "host", Lifecycle: "step", Role: model.MessageRoleUser, Text: state.Tasks},
	}
}

// HasInput reports whether an unsent input or a fresh window needs sampling.
func (w Window) HasInput(history []model.Message) bool {
	if !w.Matches(history) {
		return true
	}
	for _, m := range history[w.MessageCount:] {
		if m.Role == model.MessageRoleUser && (m.Metadata == nil || m.Metadata.Kind != "handoff" && m.Metadata.Kind != "context") {
			return true
		}
	}
	return false
}

// Prepare builds a hook that can be used with either Agent entry point.
func Prepare(config Config, current func(context.Context) (Context, error)) core.PrepareStepFunction {
	return prepare(config, current, nil)
}

// PrepareProviders schedules input, window, capability, step and live sources
// independently. Capability providers can supply a cheap Version callback.
func PrepareProviders(config Config, providers ...ContextProvider) core.PrepareStepFunction {
	return prepare(config, nil, providers)
}

func prepare(config Config, current func(context.Context) (Context, error), providers []ContextProvider) core.PrepareStepFunction {
	base := Base(config)
	compact := Compactor{}
	if config.Compact != nil {
		compact = *config.Compact
	}
	if compact.Background == nil {
		compact.Background = &BackgroundSummary{}
	}
	return func(ctx context.Context, step core.PrepareStepFunctionOptions) (context.Context, core.PrepareStepResult, error) {
		currentConfig := config
		if step.Tools != nil {
			currentConfig.Tools = step.Tools
		}
		policy := Policy(currentConfig)
		result := core.PrepareStepResult{System: new("")}
		if !config.Subagent && core.UsesHighestEffort(config.RuntimeMode) {
			result.ReasoningEffort = new(model.ReasoningEffort(core.RuntimeEffort(step.Model, config.RuntimeMode, "")))
		}
		window, err := LoadWindow(step.ContextState)
		if err != nil {
			return ctx, result, err
		}
		fragments := slices.Clone(policy)
		if len(providers) > 0 {
			events := []string{"step", "live", "capability"}
			var previous []Fragment
			if window.Matches(step.Messages) {
				for _, f := range window.Snapshot {
					if f.Source != "prompt" || f.Role != model.MessageRoleDeveloper {
						previous = append(previous, f)
					}
				}
			} else {
				events = append(events, "window")
			}
			if window.HasInput(step.Messages) {
				events = append(events, "input")
			}
			fragments, err = Collect(ctx, previous, providers, events...)
			if err != nil {
				return ctx, result, err
			}
			fragments = (InputSnapshot{Fragments: policy}).Apply(fragments)
		}
		if current != nil {
			state, err := current(ctx)
			if err != nil {
				return ctx, result, err
			}
			for _, f := range state.Fragments() {
				if f.Lifecycle != "input" || window.HasInput(step.Messages) {
					fragments = append(fragments, f)
				} else {
					for _, old := range window.Snapshot {
						if old.Kind == f.Kind {
							fragments = append(fragments, old)
						}
					}
				}
			}
		}
		messages, next, err := window.PrepareInputs(step.Messages, fragments, base, nil)
		if err != nil {
			return ctx, result, err
		}
		c := compact
		c.Definitions = core.ScriptDefinitions(currentConfig.Tools, !step.DisableHandoff)
		prepared, err := c.Prepare(ctx, step, base, window, next, messages)
		result.Messages, result.History, result.ContextState = prepared.Messages, prepared.History, prepared.ContextState
		result.ContextWindow, result.MaxOutputTokens = prepared.ContextWindow, prepared.MaxOutputTokens
		result.Compacted, result.RecordUsage = prepared.Compacted, prepared.RecordUsage
		return ctx, result, err
	}
}
