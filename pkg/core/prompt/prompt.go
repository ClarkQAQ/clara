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
	RuntimeMode string
	Mode        Mode
	Subagent    bool
	Approved    bool
	Role        string
	Tools       []core.AgentTool
	Overrides   map[string]string
	Parameters  *Parameters
}

// Parameters describe the host's actual tool semantics.
type Parameters struct {
	PlanInterface    string
	OmitSSH          bool
	Paths            string
	ExamplePath      string
	ExampleHeader    string
	ExecYieldSeconds int
	ExecTimeout      string
}

func (config Config) parameters() Parameters {
	p := Parameters{Paths: "logical workspace paths", ExamplePath: "/main.go", ExampleHeader: "/main.go", ExecYieldSeconds: 5, ExecTimeout: "defaults to 600 and has a maximum of 600"}
	if config.Parameters != nil {
		p = *config.Parameters
	}
	if p.PlanInterface == "" {
		p.PlanInterface = "terminal"
	}
	return p
}

func render(name string, config Config) string {
	if body, ok := config.Overrides[name]; ok {
		return body
	}
	var out strings.Builder
	functions := template.FuncMap{
		"milliseconds": func(seconds int) int { return seconds * 1000 },
	}
	t := template.Must(template.New(name).Funcs(functions).Parse(templateText(name)))
	if err := t.Execute(&out, config.parameters()); err != nil {
		panic(err)
	}
	return out.String()
}

func Default(name string) string {
	return render(name, Config{})
}

func templateText(name string) string {
	body, _ := templates.ReadFile(name + ".md")
	return strings.TrimSpace(string(body))
}

// System renders the base and current policy for a single request.
func System(config Config) string {
	var out []string
	if base := render("base", config); base != "" {
		out = append(out, base)
	}
	for _, fragment := range Policy(config) {
		out = append(out, fragment.Text)
	}
	return strings.Join(out, "\n\n")
}

func sections(config Config, has map[string]bool) (stable, workflow []string) {
	if has["glob"] || has["grep"] {
		stable = append(stable, "search")
	}
	if has["fs_instructions"] {
		stable = append(stable, "workspace_rules")
	}
	if has["read_skill"] {
		stable = append(stable, "skills")
	}
	if has["exec_command"] && has["write_stdin"] {
		stable = append(stable, "commands")
	}
	if has["spawn_agent"] || has["subagent_task"] {
		stable = append(stable, "tasks")
	}
	if strings.EqualFold(config.Role, "reviewer") {
		stable = append(stable, "review")
		if !config.Subagent {
			return stable, nil
		}
	}
	if !config.Subagent && (config.RuntimeMode == core.Ultra || config.RuntimeMode == core.Persistent) {
		workflow = append(workflow, core.Ultra)
		if config.RuntimeMode == core.Persistent {
			workflow = append(workflow, core.Persistent)
		}
	}
	if !config.Subagent && has["request_user_input"] && has["request_user_input_async"] {
		workflow = append(workflow, "questions")
	}
	if config.Mode == Plan {
		workflow = append(workflow, "exploration")
		if config.Subagent {
			return stable, append(workflow, "plan_child")
		}
		workflow = append(workflow, "plan")
		if has["request_user_input"] && !has["request_user_input_async"] {
			workflow = append(workflow, "plan_questions")
		}
		return stable, workflow
	}
	if (has["read"] || has["exec_command"]) && (!config.Subagent || has["edit"]) {
		workflow = append(workflow, "coding")
	}
	if has["read"] && has["edit"] {
		workflow = append(workflow, "hashline")
	}
	if has["update_plan"] {
		workflow = append(workflow, "checklist")
	}
	if has["update_goal"] {
		workflow = append(workflow, "goal")
	}
	if config.Approved {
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
	base := render("base", config)
	policy := Policy(config)
	return func(ctx context.Context, step core.PrepareStepFunctionOptions) (context.Context, core.PrepareStepResult, error) {
		result := core.PrepareStepResult{System: new("")}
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
		messages, next, err := window.PrepareWithBase(step.Messages, fragments, base)
		if err != nil {
			return ctx, result, err
		}
		next.Observe(messages, core.ToolDefinitions(config.Tools), base)
		result.Messages = messages
		result.ContextState, err = next.Marshal()
		return ctx, result, err
	}
}
