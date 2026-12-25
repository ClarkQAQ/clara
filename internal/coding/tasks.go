package coding

import (
	"context"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"clara/pkg/appwire"
	"clara/pkg/core"
	"clara/pkg/core/prompt"
	modelapi "clara/pkg/model"
	"clara/pkg/tool"
	"clara/pkg/util/errs"
)

func taskTools(backend tool.TaskBackend) []modelapi.AgentTool {
	return []modelapi.AgentTool{tool.SpawnAgent(backend), tool.RunTask(backend), tool.ListAgents(backend),
		tool.SendMessage(backend), tool.FollowupTask(backend), tool.WaitAgent(backend),
		tool.InterruptAgent(backend), tool.CloseAgent(backend)}
}

func readOnlyRole(role string) bool {
	return role == "explorer" || role == "reviewer"
}

func (c *Conversation) buildTask(ctx context.Context, spec tool.TaskSpec, scope *tool.TaskScope) (tool.TaskSetup, error) {
	meta := c.Store.Meta()
	name, effort := meta.Model, meta.Effort
	if spec.Model != "" {
		name, effort = spec.Model, string(c.CurrentConfig().Models[spec.Model].Effort)
	}
	if spec.Reasoning != "" {
		effort = spec.Reasoning
	}
	role := strings.ToLower(spec.Role)
	if spec.Reasoning == "" && (readOnlyRole(role) || tool.InPlanMode(ctx) && spec.Model == "") {
		effort = c.ModeEffort(prompt.Plan)
	}
	if meta.RuntimeMode != "" && spec.Reasoning == "" {
		effort = core.HighestEffort(c.CurrentConfig().Models[name].SupportedReasoningLevels)
	}
	model, err := c.currentModel(ctx, name, effort)
	if err != nil {
		return tool.TaskSetup{}, err
	}
	if name == "" {
		name = model.Model()
	}
	files := c.Workspace.files()
	var items []modelapi.AgentTool
	switch {
	case readOnlyRole(role) || role == "verifier":
		items = []modelapi.AgentTool{files.List(), files.Stat(), files.Instructions(), files.Read(), files.Glob(), files.Grep()}
		if scope != nil && readOnlyRole(role) {
			items = append(items, tool.SendMessage(scope))
		}
	case role == "" || role == "general":
		items = append(files.All(), taskTools(scope)...)
	default:
		return tool.TaskSetup{}, errs.New(errs.CodeInvalidArgument, "use general, explorer, reviewer or a configured external ACP role")
	}
	items = append(items, tool.ReadOutput(), c.command(c.commands.ExecCommand(), "task:"+spec.Name), c.command(c.commands.WriteStdin(), "task:"+spec.Name))
	items = hostPathTools(items)
	assignment := prompt.Fragment{Kind: "task_assignment", Source: "host task manager", Scope: spec.Name, Lifecycle: "session", Role: modelapi.MessageRoleUser, Text: jsonText(struct {
		Name, Role    string
		ForkedHistory bool
	}{spec.Name, role, spec.Fork})}
	options := preparation{assignment: &assignment, task: scope}
	result := tool.TaskSetup{ModelName: name, RuntimeMode: meta.RuntimeMode, MaxRetries: c.CurrentConfig().Connection().RequestMaxRetries, Model: model, Tools: items,
		CaptureInput: c.captureInput(prompt.Execute, role, model, items, false, options),
		PrepareStep:  c.prepare(prompt.Execute, role, model, items, nil, false, options)}
	result.DynamicToolNames = []string{"image_view", "read_skill", "read_skill_resource"}
	if readOnlyRole(role) {
		result.Authorize = func(ctx context.Context, info modelapi.ToolInfo, call modelapi.ToolCall) error {
			if tool.InPlanMode(ctx) || info.Name == "send_message" {
				return nil
			}
			err := tool.PlanOnly(ctx, info, call)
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
