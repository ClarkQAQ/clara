package coding

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"clara/pkg/appwire"
	"clara/pkg/core/prompt"
	modelapi "clara/pkg/model"
	"clara/pkg/tool/plan"
	"clara/pkg/tool/subagent"
	"clara/pkg/util/errs"
)

func taskTools(backend subagent.Backend, main bool) []modelapi.AgentTool {
	if router, ok := backend.(*taskRouter); ok {
		return subagent.ToolsWithACP(router.local.(*subagent.Scope), router.external, router)
	}
	scope, _ := backend.(*subagent.Scope)
	return subagent.Tools(scope, main)
}

func readOnlyRole(role string) bool {
	return role == "explorer" || role == "reviewer"
}

func authorizeReadOnlyTask(ctx context.Context, info modelapi.ToolInfo, call modelapi.ToolCall) error {
	if info.Name == "shell" || subagent.IsTool(info.Name) {
		return nil
	}
	return plan.Only(ctx, info, call)
}

func (c *Conversation) buildTask(ctx context.Context, spec subagent.Spec, scope *subagent.Scope) (subagent.Setup, error) {
	meta := c.Store.Meta()
	name := meta.Model
	if spec.Model != "" {
		name = spec.Model
	}
	role := strings.ToLower(spec.Role)
	profile := c.CurrentConfig().Models[name]
	effort := meta.Effort
	switch {
	case spec.Reasoning != "":
		effort = spec.Reasoning
	case readOnlyRole(role) || plan.InMode(ctx) && spec.Model == "":
		effort = savedPlanEffort(meta)
		if spec.Model != "" && !profile.Allows(modelapi.ReasoningEffort(effort)) {
			effort = string(profile.Effort)
		}
	case spec.Model != "":
		effort = string(profile.Effort)
	}
	model, err := c.currentModel(ctx, name, effort)
	if err != nil {
		return subagent.Setup{}, err
	}
	if name == "" {
		name = model.Model()
	}
	workspace := c.Workspace
	if loc := spec.Location; loc != nil {
		if loc.Folder == "" || loc.Machine != "" && loc.Machine != "local" {
			return subagent.Setup{}, errors.New("use a local folder for a Clara Code subagent")
		}
		folder := loc.Folder
		if !filepath.IsAbs(folder) {
			folder = filepath.Join(workspace.Cwd, folder)
		}
		workspace, err = ResolveWorkspace(folder)
		if err != nil {
			return subagent.Setup{}, err
		}
	}
	files := workspace.files()
	files.ImageOptions = imageOptions(c.CurrentConfig().ImagesFor(name))
	var items []modelapi.AgentTool
	switch {
	case readOnlyRole(role) || role == "verifier":
		items = []modelapi.AgentTool{files.Read(), files.View()}
		if scope != nil && readOnlyRole(role) {

			items = append(items, subagent.Tools(scope, false)...)
		}
	case role == "" || role == "general":
		items = append(files.All(), taskTools(scope, false)...)
	default:
		return subagent.Setup{}, errs.New(errs.CodeInvalidArgument, "use general, explorer, reviewer or a configured external ACP role")
	}
	if !profile.Images() {
		items = slices.DeleteFunc(items, func(item modelapi.AgentTool) bool { return item.Info().Name == "view" })
	}
	items = append(items, c.shellTool(workspace))
	items = append(items, c.TerminalManager.Tools()...)
	items = append(items, c.channels.Load().Tools(workspace.Native, false)...)
	items = hostPathTools(items)
	assignment := prompt.Fragment{Kind: "task_assignment", Source: "host task manager", Scope: spec.Name, Lifecycle: "session", Role: modelapi.MessageRoleUser, Text: jsonText(struct {
		Name, Role    string
		ForkedHistory bool
	}{spec.Name, role, spec.Fork})}
	options := preparation{workspace: &workspace, assignment: &assignment, task: scope}
	result := subagent.Setup{Provider: model.Provider(), Effort: effort, ModelName: name, RuntimeMode: meta.RuntimeMode, MaxRetries: c.CurrentConfig().Connection().RequestMaxRetries, Model: model, Tools: items,
		Location:     &subagent.Location{Folder: workspace.Cwd, Machine: "local"},
		CaptureInput: c.captureInput(prompt.Execute, role, model, items, false, options),
		PrepareStep:  c.prepare(prompt.Execute, role, model, items, nil, false, options)}
	if readOnlyRole(role) {
		result.Authorize = func(ctx context.Context, info modelapi.ToolInfo, call modelapi.ToolCall) error {
			if plan.InMode(ctx) {
				return nil
			}
			err := authorizeReadOnlyTask(ctx, info, call)
			if errs.IsCode(err, errs.CodeForbidden) {
				return errs.New(errs.CodeForbidden, "This tool is unavailable to the read-only "+role+" role during execution.")
			}
			return err
		}
	}
	return result, nil
}

type taskRouter struct {
	mu       sync.Mutex
	local    subagent.Backend
	external *subagent.ACPBackend
}

func (r *taskRouter) Spawn(ctx context.Context, spec subagent.Spec) (subagent.Info, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	tasks, err := r.List(ctx)
	if err != nil {
		return subagent.Info{}, err
	}
	for _, task := range tasks {
		if (task.Name == spec.Name || task.ID == spec.Name) && task.Status != "closed" {
			return subagent.Info{}, errs.New(errs.CodeConflict, "agent name already in use; reuse the existing agent with clara__subagent__send or choose a different name")
		}
	}
	if _, ok := r.external.Agents[spec.Role]; ok {
		return r.external.Spawn(ctx, spec)
	}
	return r.local.Spawn(ctx, spec)
}

func (r *taskRouter) backend(ctx context.Context, target string) subagent.Backend {
	tasks, _ := r.external.List(ctx)
	for _, task := range tasks {
		if task.ID == target || task.Name == target {
			return r.external
		}
	}
	return r.local
}

func (r *taskRouter) Send(ctx context.Context, target, text string, follow bool) error {
	return r.backend(ctx, target).Send(ctx, target, text, follow)
}

func (r *taskRouter) Wait(ctx context.Context, target string, timeout time.Duration) (subagent.Info, error) {
	return r.backend(ctx, target).Wait(ctx, target, timeout)
}

func (r *taskRouter) Interrupt(ctx context.Context, target string) error {
	return r.backend(ctx, target).Interrupt(ctx, target)
}

func (r *taskRouter) CloseTask(ctx context.Context, target string) error {
	return r.backend(ctx, target).CloseTask(ctx, target)
}

func (r *taskRouter) List(ctx context.Context) ([]subagent.Info, error) {
	local, err := r.local.List(ctx)
	if err != nil {
		return nil, err
	}
	external, err := r.external.List(ctx)
	return append(slices.Clone(local), external...), err
}

func (r *taskRouter) Review(ctx context.Context, target string, in subagent.Review) (subagent.Info, error) {
	backend, ok := r.backend(ctx, target).(subagent.Reviewer)
	if !ok {
		return subagent.Info{}, errs.ErrUnsupported
	}
	return backend.Review(ctx, target, in)
}

func (c *Conversation) taskSource(ctx context.Context, ref subagent.DecisionSource) (subagent.DecisionQuote, error) {
	var out subagent.DecisionQuote
	turn, seq, ok := strings.Cut(ref.Message, ":")
	n, err := strconv.ParseInt(seq, 10, 64)
	if !ok || err != nil || turn == "" || n <= 0 {
		return out, errs.New(errs.CodeInvalidArgument, "select a message from this session with turnId:sequence")
	}
	pos := appwire.MessagePosition{SessionID: c.Store.Meta().ID, TurnID: turn, Sequence: n}
	var text strings.Builder
	for {
		page, err := c.Store.ReadMessages(ctx, appwire.MessageQuery{Anchor: pos})
		if err != nil {
			return out, err
		}
		if page.Message.Coverage != "complete" {
			return out, errs.New(errs.CodeInvalidArgument, "the full message is unavailable; check the original instructions before delegating")
		}
		text.WriteString(page.Message.Text)
		if page.Continue == nil {
			return subagent.DecisionQuote{DecisionSource: ref, Owner: pos.SessionID, Role: page.Message.Role, Text: text.String()}, nil
		}
		pos = *page.Continue
	}
}
