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
	"clara/pkg/tool"
	"clara/pkg/util/errs"
)

func taskTools(backend tool.TaskBackend, main bool) []modelapi.AgentTool {
	items := []modelapi.AgentTool{tool.SpawnAgent(backend), tool.RunTask(backend), tool.ListAgents(backend),
		tool.SendMessage(backend), tool.FollowupTask(backend), tool.WaitAgent(backend),
		tool.InterruptAgent(backend), tool.CloseAgent(backend)}
	if router, ok := backend.(*taskRouter); ok {
		backend = router.local
	}
	scope, _ := backend.(*tool.TaskScope)
	return append(items, tool.SubagentTools(scope, main)...)
}

func readOnlyRole(role string) bool {
	return role == "explorer" || role == "reviewer"
}

func authorizeReadOnlyTask(ctx context.Context, info modelapi.ToolInfo, call modelapi.ToolCall) error {
	if info.Name == "send_message" || tool.SubagentTool(info.Name) {
		return nil
	}
	return tool.PlanOnly(ctx, info, call)
}

func (c *Conversation) buildTask(ctx context.Context, spec tool.TaskSpec, scope *tool.TaskScope) (tool.TaskSetup, error) {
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
	case readOnlyRole(role) || tool.InPlanMode(ctx) && spec.Model == "":
		effort = savedPlanEffort(meta)
		if spec.Model != "" && !profile.Allows(modelapi.ReasoningEffort(effort)) {
			effort = string(profile.Effort)
		}
	case spec.Model != "":
		effort = string(profile.Effort)
	}
	model, err := c.currentModel(ctx, name, effort)
	if err != nil {
		return tool.TaskSetup{}, err
	}
	if name == "" {
		name = model.Model()
	}
	workspace := c.Workspace
	if loc := spec.Location; loc != nil {
		if loc.Folder == "" || loc.Machine != "" && loc.Machine != "local" {
			return tool.TaskSetup{}, errors.New("use a local folder for a Clara Code subagent")
		}
		folder := loc.Folder
		if !filepath.IsAbs(folder) {
			folder = filepath.Join(workspace.Cwd, folder)
		}
		workspace, err = ResolveWorkspace(folder)
		if err != nil {
			return tool.TaskSetup{}, err
		}
	}
	files := workspace.files()
	files.ImageOptions = imageOptions(c.CurrentConfig().Images.Defaults())
	var items []modelapi.AgentTool
	switch {
	case readOnlyRole(role) || role == "verifier":
		items = []modelapi.AgentTool{files.List(), files.Stat(), files.Instructions(), files.Read(), files.View(), files.Glob(), files.Grep()}
		if scope != nil && readOnlyRole(role) {
			items = append(items, tool.SendMessage(scope))
			items = append(items, tool.SubagentTools(scope, false)...)
		}
	case role == "" || role == "general":
		items = append(files.All(), taskTools(scope, false)...)
	default:
		return tool.TaskSetup{}, errs.New(errs.CodeInvalidArgument, "use general, explorer, reviewer or a configured external ACP role")
	}
	if !profile.Images() {
		items = slices.DeleteFunc(items, func(item modelapi.AgentTool) bool { return item.Info().Name == "view" })
	}
	items = append(items, tool.ReadOutput(), c.shellTool(workspace))
	items = append(items, c.TerminalManager.Tools()...)
	items = hostPathTools(items)
	assignment := prompt.Fragment{Kind: "task_assignment", Source: "host task manager", Scope: spec.Name, Lifecycle: "session", Role: modelapi.MessageRoleUser, Text: jsonText(struct {
		Name, Role    string
		ForkedHistory bool
	}{spec.Name, role, spec.Fork})}
	options := preparation{workspace: &workspace, assignment: &assignment, task: scope}
	result := tool.TaskSetup{Provider: model.Provider(), Effort: effort, ModelName: name, RuntimeMode: meta.RuntimeMode, MaxRetries: c.CurrentConfig().Connection().RequestMaxRetries, Model: model, Tools: items,
		CaptureInput: c.captureInput(prompt.Execute, role, model, items, false, options),
		PrepareStep:  c.prepare(prompt.Execute, role, model, items, nil, false, options)}
	result.DynamicToolNames = []string{"read_skill", "read_skill_resource"}
	if readOnlyRole(role) {
		result.Authorize = func(ctx context.Context, info modelapi.ToolInfo, call modelapi.ToolCall) error {
			if tool.InPlanMode(ctx) {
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
	local    tool.TaskBackend
	external *tool.ACPTaskBackend
}

func (r *taskRouter) Spawn(ctx context.Context, spec tool.TaskSpec) (tool.TaskInfo, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	tasks, err := r.List(ctx)
	if err != nil {
		return tool.TaskInfo{}, err
	}
	for _, task := range tasks {
		if (task.Name == spec.Name || task.ID == spec.Name) && task.Status != "closed" {
			return tool.TaskInfo{}, errs.New(errs.CodeConflict, "task_name is already in use; reuse its existing id with followup_task, or choose a different task_name")
		}
	}
	if _, ok := r.external.Agents[spec.Role]; ok {
		return r.external.Spawn(ctx, spec)
	}
	return r.local.Spawn(ctx, spec)
}

func (r *taskRouter) backend(ctx context.Context, target string) tool.TaskBackend {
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

func (r *taskRouter) Wait(ctx context.Context, target string, timeout time.Duration) (tool.TaskInfo, error) {
	return r.backend(ctx, target).Wait(ctx, target, timeout)
}

func (r *taskRouter) Interrupt(ctx context.Context, target string) error {
	return r.backend(ctx, target).Interrupt(ctx, target)
}

func (r *taskRouter) CloseTask(ctx context.Context, target string) error {
	return r.backend(ctx, target).CloseTask(ctx, target)
}

func (r *taskRouter) List(ctx context.Context) ([]tool.TaskInfo, error) {
	local, err := r.local.List(ctx)
	if err != nil {
		return nil, err
	}
	external, err := r.external.List(ctx)
	return append(slices.Clone(local), external...), err
}

func (r *taskRouter) Review(ctx context.Context, target string, in tool.TaskReview) (tool.TaskInfo, error) {
	backend, ok := r.backend(ctx, target).(tool.TaskReviewer)
	if !ok {
		return tool.TaskInfo{}, errs.ErrUnsupported
	}
	return backend.Review(ctx, target, in)
}

func (c *Conversation) taskSource(ctx context.Context, ref tool.DecisionSource) (tool.DecisionQuote, error) {
	var out tool.DecisionQuote
	turn, seq, ok := strings.Cut(ref.Message, ":")
	n, err := strconv.ParseInt(seq, 10, 64)
	if !ok || err != nil || turn == "" || n <= 0 {
		return out, errs.New(errs.CodeInvalidArgument, "select a message from this session with turnId:sequence")
	}
	pos := appwire.MessagePosition{SessionID: c.Store.Meta().ID, TurnID: turn, Sequence: n}
	var text strings.Builder
	for {
		page, err := c.ReadMessages(ctx, appwire.MessageQuery{Anchor: pos})
		if err != nil {
			return out, err
		}
		if page.Message.Coverage != "complete" {
			return out, errs.New(errs.CodeInvalidArgument, "the full message is unavailable; check the original instructions before delegating")
		}
		text.WriteString(page.Message.Text)
		if page.Continue == nil {
			return tool.DecisionQuote{DecisionSource: ref, Owner: pos.SessionID, Role: page.Message.Role, Text: text.String()}, nil
		}
		pos = *page.Continue
	}
}
