// Package host assembles a Coding Agent from the public Clara Core library.
package host

import (
	"cmp"
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"flag"
	"slices"
	"strings"

	"clara/pkg/core"
	"clara/pkg/core/prompt"
	modelapi "clara/pkg/model"
	filestool "clara/pkg/tool/files"
	"clara/pkg/tool/fs"
	goaltool "clara/pkg/tool/goal"
	plantool "clara/pkg/tool/plan"
	"clara/pkg/tool/question"
	"clara/pkg/tool/run"
	"clara/pkg/tool/shell"
	"clara/pkg/tool/subagent"
)

type Config struct {
	Model        modelapi.LanguageModel
	SelectModel  func(context.Context, string) (modelapi.LanguageModel, error)
	FS           fs.FS
	Runner       shell.Runner
	Workspace    string
	Store        core.Store
	Questions    bool
	Authorize    core.ToolAuthorizer
	ExtraTools   []core.AgentTool
	DynamicTools func() []core.AgentTool
	Compact      prompt.Compactor
}

// CompactionFlags shares the same token policy across both example hosts.
func CompactionFlags(flags *flag.FlagSet) *prompt.Compactor {
	policy := prompt.DefaultCompactionPolicy()
	compact := &prompt.Compactor{Policy: &policy}
	flags.Int64Var(&compact.BudgetTokens, "context-window", 0, "model context window in tokens (0 uses the model or SDK default)")
	flags.Int64Var(&compact.MaxOutputTokens, "max-output-tokens", 0, "intended model output limit for early truncation detection")
	flags.Int64Var(&policy.ReserveTokens, "reserve-tokens", policy.ReserveTokens, "tokens reserved for blocking compaction")
	flags.Int64Var(&policy.BackgroundTokens, "background-tokens", policy.BackgroundTokens, "extra tokens for starting a background summary (0 disables)")
	flags.Int64Var(&policy.KeepRecentTokens, "keep-recent-tokens", policy.KeepRecentTokens, "target tokens of recent history to preserve")
	flags.IntVar(&compact.BudgetBytes, "context-bytes", 0, "optional serialized context budget in bytes")
	return compact
}

type Conversation struct {
	Session   *core.Session
	Goal      *goaltool.Goal
	config    Config
	questions questionQueue
	storage   fs.FS
	items     []core.AgentTool
	plan      *plantool.Memory
	runtime   run.Runtime
	commands  *shell.Commands
	cancel    context.CancelFunc
}

func Open(ctx context.Context, config Config, id string) (*Conversation, error) {
	if config.Model == nil || config.FS == nil {
		return nil, errors.New("host needs a model and filesystem")
	}
	if config.Compact.BudgetTokens < 0 || config.Compact.BudgetBytes < 0 || config.Compact.MaxOutputTokens < 0 {
		return nil, errors.New("model context and output limits must be non-negative")
	}
	if config.Compact.Policy != nil {
		if err := config.Compact.Policy.Validate(); err != nil {
			return nil, err
		}
	}
	lifetime, cancel := context.WithCancel(context.WithoutCancel(ctx))
	host := &Conversation{config: config, storage: config.FS, Goal: &goaltool.Goal{}, plan: &plantool.Memory{}, cancel: cancel}
	files := filestool.New(config.FS)
	host.items = append(files.All(),
		plantool.UpdateTool(host.plan), plantool.Get(host.plan))
	if config.Runner != nil {
		host.commands = shell.NewCommands(config.Runner)
		host.commands.Context = lifetime
		host.items = append(host.items, host.commands.Shell())
	}
	if config.Questions {
		host.items = append(host.items, question.Tools()...)
	}
	host.items = append(host.items, config.ExtraTools...)
	manager := subagent.NewManager(host.buildTask, 4, 3)
	allowed := append(slices.Clone(host.items), subagent.Tools(nil, false)...)
	names := make([]string, 0, len(allowed))
	for _, item := range allowed {
		names = append(names, item.Info().Name)
	}
	host.runtime.Tasks = manager.Scope(lifetime, "", subagent.ScopeOptions{
		AllowedTools: names, Authorize: config.Authorize,
		History: func() []modelapi.Message { return host.Session.Messages() },
		Publish: func(ctx context.Context, info subagent.Info) error {
			return host.Session.Emit(ctx, "task.updated", info)
		},
	})
	host.items = append(host.items, subagent.Tools(host.runtime.Tasks, true)...)
	engine := core.NewAgent(config.Model, core.WithTools(host.items...))
	var err error
	if id == "" {
		host.Session, err = core.NewSession(ctx, engine, config.Store)
	} else {
		host.Session, err = core.OpenSession(ctx, engine, config.Store, id)
	}
	if err != nil {
		cancel()
		return nil, err
	}
	if id != "" {
		if err := host.resume(lifetime); err != nil {
			return nil, errors.Join(err, host.Close(ctx))
		}
	}
	return host, nil
}

func (h *Conversation) resume(ctx context.Context) error {
	if h.config.Questions {
		h.questions.restore(h.Session.Messages())
	}
	window, err := prompt.LoadWindow(h.Session.ContextState())
	if err != nil {
		return err
	}
	mode := prompt.Execute
	if slices.ContainsFunc(window.Snapshot, func(f prompt.Fragment) bool { return f.Kind == "mode_workflow" && f.Scope == "plan" }) {
		mode = prompt.Plan
	}
	_, err = h.Session.ResumeScript(ctx, h.Call(mode))
	return err
}

func (h *Conversation) Call(mode prompt.Mode) core.AgentStreamCall {
	call := core.AgentStreamCall{AuthorizeTool: h.config.Authorize, CodeMode: &core.CodeMode{Subagents: h.runtime.Tasks}}
	h.runtime.Bind(&call)
	if mode == prompt.Plan {
		call.AuthorizeTool = func(ctx context.Context, info modelapi.ToolInfo, toolCall modelapi.ToolCall) error {
			if err := plantool.Exploration(ctx, info, toolCall); err != nil {
				return err
			}
			if h.config.Authorize != nil {
				return h.config.Authorize(ctx, info, toolCall)
			}
			return nil
		}
	} else {
		call.FollowUp = h.Goal.NextTurn
		call.OnStreamFinish = func(usage modelapi.Usage, _ modelapi.FinishReason, _ modelapi.ProviderMetadata) error {
			h.Goal.Charge(usage)
			return nil
		}
	}
	call.PrepareStep = h.prepare(mode, "", h.items, h.plan, h.Goal, h.runtime.Tasks)
	call.OnToolResult = func(item modelapi.ToolResultContent) error {
		if _, failed := modelapi.AsToolResultOutputType[modelapi.ToolResultOutputContentError](item.Result); failed {
			return nil
		}
		switch item.ToolName {
		case "clara__plan__update":
			state, err := h.plan.GetPlan(context.Background())
			if err != nil {
				return err
			}
			return h.Session.Emit(context.Background(), "plan.updated", state)
		case "update_goal":
			return h.Session.Emit(context.Background(), "goal.updated", h.Goal.State())
		default:
			return nil
		}
	}
	if h.config.Questions {
		question.Bind(&call)
		call.OnStepFinish = h.postQuestions
	}
	return call
}

func (h *Conversation) Start(ctx context.Context, mode prompt.Mode, text string) (*core.Run, error) {
	call := h.Call(mode)
	call.Prompt = text
	return h.Session.Start(ctx, call)
}

func (h *Conversation) Close(ctx context.Context) error {
	h.cancel()
	err := errors.Join(h.Session.Close(ctx), h.runtime.Tasks.Close(ctx))
	if h.commands != nil {
		err = errors.Join(err, h.commands.Close())
	}
	return err
}

//go:embed goal.md
var goalInstructions string

func (h *Conversation) prepare(inputMode prompt.Mode, role string, registered []core.AgentTool, plan *plantool.Memory, goal *goaltool.Goal, scope *subagent.Scope) core.PrepareStepFunction {
	base := prompt.Base(prompt.Config{Role: role, Subagent: role != ""})
	var background prompt.BackgroundSummary
	return func(ctx context.Context, step core.PrepareStepFunctionOptions) (context.Context, core.PrepareStepResult, error) {
		items := append([]core.AgentTool{}, registered...)
		if role == "" && h.config.DynamicTools != nil {
			items = append(items, h.config.DynamicTools()...)
		}
		mode := inputMode
		if role == "" {
			ctx = plantool.WithMode(ctx, mode == prompt.Plan)
		} else if plantool.InMode(ctx) {
			mode = prompt.Plan
		}
		activeGoal := goal != nil && mode == prompt.Execute && goal.State().Status == goaltool.Active
		if activeGoal {
			items = append(items, goal.Get(), goal.Update())
		}
		items = scope.PromptTools(items)
		config := prompt.Config{Mode: mode, Tools: items, Role: role, Subagent: role != ""}
		state := prompt.Context{Workspace: h.config.Workspace}
		window, err := prompt.LoadWindow(step.ContextState)
		if err != nil {
			return ctx, core.PrepareStepResult{}, err
		}
		if window.HasInput(step.Messages) {
			state.Rules, err = fs.Instructions(ctx, h.storage, "/")
			if err != nil {
				return ctx, core.PrepareStepResult{}, err
			}
		} else {
			for _, f := range window.Snapshot {
				if f.Kind == "workspace_instructions" {
					state.Rules = f.Text
				}
			}
		}
		if plan != nil {
			checklist, err := plan.GetPlan(ctx)
			if err != nil {
				return ctx, core.PrepareStepResult{}, err
			}
			if len(checklist.Steps) > 0 {
				state.Plan = asJSON(checklist)
			}
		}
		if goal != nil && goal.State().Status != "" {
			state.Goal = asJSON(goal.State())
		}
		if role == "" {
			tasks, err := scope.List(ctx)
			if err != nil {
				return ctx, core.PrepareStepResult{}, err
			}
			tasks = slices.DeleteFunc(tasks, func(task subagent.Info) bool { return task.Archived })
			for i := range tasks {
				tasks[i].Result, tasks[i].Structured = "", nil
			}
			if len(tasks) > 0 {
				state.Tasks = asJSON(tasks)
			}
		}
		fragments := prompt.Policy(config)
		if activeGoal {
			fragments = append(fragments, prompt.Fragment{Kind: "goal_workflow", Source: "example", Lifecycle: "step", Role: modelapi.MessageRoleDeveloper, Text: goalInstructions})
		}
		fragments = append(fragments, state.Fragments()...)
		if role == "" {
			fragments = h.runtime.PrepareStep(fragments, step.Messages, window.Snapshot, step.RecoverContext)
		}
		request, next, err := window.PrepareWithBase(step.Messages, fragments, base)
		if err != nil {
			return ctx, core.PrepareStepResult{}, err
		}
		compactor := h.config.Compact
		compactor.Definitions = scope.PromptDefinitions(items)
		compactor.Background = &background
		compactor.Scope = prompt.SummaryScope{
			Conversation: h.Session.ID(), Branch: cmp.Or(role, "main"), Source: string(mode),
		}
		result, err := compactor.Prepare(ctx, step, base, window, next, request)
		result.Tools = items
		return ctx, result, err
	}
}

func (h *Conversation) buildTask(ctx context.Context, spec subagent.Spec, scope *subagent.Scope) (subagent.Setup, error) {
	model := h.config.Model
	if spec.Model != "" {
		if h.config.SelectModel == nil {
			return subagent.Setup{}, errors.New("host did not configure model selection")
		}
		var err error
		model, err = h.config.SelectModel(ctx, spec.Model)
		if err != nil {
			return subagent.Setup{}, err
		}
	}
	files := filestool.New(h.storage)
	plan := &plantool.Memory{}
	items := []core.AgentTool{files.Read()}
	role := strings.ToLower(spec.Role)
	switch role {
	case "explorer", "reviewer", "image":
		items = append(items, files.View())
	case "search":
		for _, item := range h.config.ExtraTools {
			if name := item.Info().Name; name == "clara__web__search" || name == "clara__web__fetch" {
				items = append(items, item)
			}
		}
	case "general":
		items = append(files.All(), plantool.Get(plan), plantool.UpdateTool(plan))
	default:
		return subagent.Setup{}, errors.New("unknown role. Use general, explorer, reviewer, search or image")
	}
	items = append(items, subagent.Tools(scope, false)...)
	if h.commands != nil && (role == "explorer" || role == "reviewer" || role == "general") {
		items = append(items, h.commands.Shell())
	}
	return subagent.Setup{Model: model, Provider: model.Provider(), ModelName: model.Model(), Tools: items,
		PrepareStep: h.prepare(prompt.Execute, role, items, plan, nil, scope)}, nil
}

func asJSON(value any) string {
	body, err := json.Marshal(value)
	if err != nil {
		return ""
	}
	return string(body)
}
