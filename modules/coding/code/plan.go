package coding

import (
	"context"
	"strings"

	session "clara/internal/selected/coding/code/store"
	"clara/internal/selected/settings/code"
	"clara/pkg/appwire"
	"clara/pkg/core"
	"clara/pkg/core/prompt"
	"clara/pkg/model"
	"clara/pkg/tool"
	plantool "clara/pkg/tool/plan"
	"clara/pkg/util/errs"
)

type planRun struct {
	session.PlanExecution
	document string
}

func (c *Conversation) SetPlanMode(enabled bool) error {
	c.startMu.Lock()
	defer c.startMu.Unlock()
	cancel, err := c.Store.SetPlanMode(enabled)
	if err == nil {
		c.cancelSuggestion()
	}
	if err == nil && cancel {
		c.cancelPlanRun()
	}
	return err
}

func (c *Conversation) PausePlan() error {
	c.startMu.Lock()
	defer c.startMu.Unlock()
	cancel, err := c.Store.PausePlan()
	if err == nil && cancel {
		c.cancelPlanRun()
	}
	return err
}

func (c *Conversation) DiscardPlan(id string) error {
	c.startMu.Lock()
	defer c.startMu.Unlock()
	cancel, err := c.Store.DiscardPlan(id)
	if err == nil && cancel {
		c.cancelPlanRun()
	}
	return err
}

func (c *Conversation) cancelPlanRun() {
	if run := c.Session.Active(); run != nil {
		run.Cancel()
	}
}

func (c *Conversation) ApprovePlan(ctx context.Context, source, id string) (*core.Run, error) {
	c.startMu.Lock()
	defer c.startMu.Unlock()
	store := c.Store
	if source != "" && source != c.Session.ID() {
		var err error
		store, err = session.OpenContext(c.Host.Config.Timeouts.Context(ctx), c.Host.Config.Home, source, c.Workspace.Root)
		if err != nil {
			return nil, err
		}
		defer store.Close()
		if mode := store.Meta().PlanMode; mode != nil && !*mode {
			return nil, errs.ErrConflict
		}
	}
	return c.startPlan(ctx, store, id, true)
}

func (c *Conversation) ResumePlan(ctx context.Context, id string) (*core.Run, error) {
	c.startMu.Lock()
	defer c.startMu.Unlock()
	return c.startPlan(ctx, c.Store, id, false)
}

func (c *Conversation) startPlan(ctx context.Context, store *session.Store, id string, approval bool) (*core.Run, error) {
	if c.Session.Active() != nil {
		return nil, errs.ErrBusy
	}
	if err := c.ensureModel(ctx); err != nil {
		return nil, err
	}
	execution, err := planExecution(ctx, store, id, approval)
	if err != nil {
		return nil, err
	}
	if approval {
		execution.ModeAfterApproval = new(!setting.Enabled(c.Host.Config.DisablePlanModeOnApproval))
	}
	call := c.planCall(execution)
	return c.startRun(session.WithPlanExecution(ctx, execution.PlanExecution), call, true)
}

func planExecution(ctx context.Context, store *session.Store, id string, approval bool) (*planRun, error) {
	meta := store.Meta()
	if approval && (meta.PlanMode == nil || !*meta.PlanMode) {
		return nil, errs.ErrConflict
	}
	if !approval && (meta.PendingPlan != nil || !meta.Plan.Unfinished()) {
		return nil, errs.ErrConflict
	}
	plan, document, err := store.PlanDocument(ctx, id, approval)
	if err != nil {
		return nil, err
	}
	return &planRun{PlanExecution: session.PlanExecution{Plan: plan, Approval: approval}, document: document}, nil
}

func (c *Conversation) planCall(execution *planRun) core.AgentStreamCall {
	call := c.call(prompt.Execute, execution)
	if !execution.Approval {
		call.Messages = []model.Message{continuePlan("Continue the approved plan.")}
	} else if execution.ModeAfterApproval != nil {
		call.Messages = []model.Message{model.NewUserMessage(appwire.PlanApprovalPrompt)}
	} else {
		call.Messages = []model.Message{model.NewUserMessage("Implement the approved plan and verify its acceptance criteria.\n\n" + execution.document)}
	}
	return call
}

func continuePlan(text string) model.Message {
	message := model.NewUserMessage(text)
	message.Metadata = &model.MessageMetadata{Kind: model.MessageKindInternalTurn}
	return message
}

func (c *Conversation) trackedPlanTools(id string) (model.AgentTool, model.AgentTool) {
	read := tool.Func(tool.Definition{Name: "clara__plan__get", OutputSchema: tool.ResultSchema[trackedPlanContext](), Description: plantool.GetDescription,
		Effects: []tool.Effect{tool.EffectRead}, ParallelSafe: true}, func(context.Context, struct{}) (tool.Result, error) {
		plan, checklist, ok := c.Store.TrackedPlan(id)
		if !ok {
			return tool.ErrorResult("The plan is no longer current."), nil
		}
		return tool.TextResult(jsonText(planContext(plan, checklist))), nil
	})
	update := plantool.UpdateTracked(func(ctx context.Context, update plantool.Update) error {
		return c.Store.UpdateTrackedPlan(ctx, id, update)
	})
	return read, update
}

type trackedPlanContext struct {
	Status    string         `json:"status"`
	Objective string         `json:"objective,omitempty"`
	Summary   string         `json:"summary,omitempty"`
	Checklist plantool.State `json:"checklist"`
}

func planContext(plan session.Plan, checklist plantool.State) trackedPlanContext {
	return trackedPlanContext{plan.Status, strings.TrimSpace(plan.Objective), plan.Summary, checklist}
}
