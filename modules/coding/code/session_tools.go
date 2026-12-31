package coding

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"time"

	session "clara/internal/selected/coding/code/store"
	"clara/pkg/appwire"
	"clara/pkg/core"
	sessiontool "clara/pkg/tool/session"
	"clara/pkg/util/errs"
	"clara/pkg/util/filelock"
	"clara/pkg/util/id"
)

// Polling intervals affect idle wake-up latency only. The inbox is durable,
// ordered by insertion, and a wait ends on receipt or caller cancellation.
const sessionPollInterval = 200 * time.Millisecond

func (c *Conversation) sessionTool(ctx context.Context, op string, in sessiontool.Input, callID string) (any, error) {
	home := c.Host.Config.Home
	source := c.Store.Meta().ID
	switch op {
	case "list":
		return session.FindSessions(ctx, home, source, in)
	case "make":
		return c.makeSession(ctx, in)
	}
	if !session.ValidID(in.ID) || in.ID == source {
		return nil, errors.New("select another saved session")
	}
	switch op {
	case "config", "answer":
		return c.readSession(ctx, op, in)
	}
	if callID == "" {
		callID = id.New("call")
	}
	for i, p := range in.Attachments {
		if !filepath.IsAbs(p) {
			in.Attachments[i] = filepath.Join(c.Workspace.Cwd, p)
		}
	}
	raw, err := json.Marshal(in)
	if err != nil {
		return nil, err
	}
	key := id.Derive("delivery", "session", source+"\x00"+callID)
	d, err := session.PostSession(ctx, home, source, in.ID, key, op, raw)
	if err != nil {
		return nil, err
	}
	defer d.Close()
	// The per-session file lock serializes recovery and owner election. If
	// another owner exits between posting and accepting, retry the same row.
	ticker := time.NewTicker(sessionPollInterval / 4)
	defer ticker.Stop()
	var nextWake time.Time
	for {
		out, done, err := d.Receipt(ctx)
		if done || err != nil {
			return out, err
		}
		if time.Now().After(nextWake) {
			if err := c.wakeSession(ctx, in.ID); err != nil && !errors.Is(err, filelock.ErrBusy) {
				if out, done, receiptErr := d.Receipt(ctx); done || receiptErr != nil {
					return out, receiptErr
				}
				return nil, fmt.Errorf("session delivery %s is pending: %w", key, err)
			}
			nextWake = time.Now().Add(sessionPollInterval)
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-ticker.C:
		}
	}
}

func (c *Conversation) sessionHost() Host {
	h := c.Host
	h.Config.Options.Model = ""
	h.Config.Options.Overrides = nil
	h.listModels = false
	h.temporarySession = true
	return h
}

func (c *Conversation) makeSession(ctx context.Context, in sessiontool.Input) (any, error) {
	path := c.Workspace.Cwd
	if in.ProjectID != nil && *in.ProjectID != "" {
		path = *in.ProjectID
	}
	if in.Cwd != nil {
		path = *in.Cwd
	}
	if !filepath.IsAbs(path) {
		path = filepath.Join(c.Workspace.Cwd, path)
	}
	workspace, err := ResolveWorkspace(path)
	if err != nil {
		return nil, err
	}
	h := c.sessionHost()
	// Configure the target against its own project before persisting anything.
	config, err := h.Config.Reload(ctx, workspace.Cwd, workspace.Root)
	if err != nil {
		return nil, err
	}
	config, err = config.ForSession(ctx, appwire.Selection{}, false)
	if err != nil {
		return nil, err
	}
	model := config.DefaultModel
	if in.ModelAlias != nil {
		model = *in.ModelAlias
	}
	effort := string(config.ReasoningEffort)
	if in.Effort != nil {
		effort = *in.Effort
	}
	if in.RuntimeMode != nil {
		config.RuntimeMode = runtimeName(*in.RuntimeMode)
	}
	if !core.ValidRuntime(config.RuntimeMode) {
		return nil, errors.New("invalid runtime mode")
	}
	meta := session.Meta{Title: in.Title, Project: workspace.Root, Cwd: workspace.Cwd, Model: model, Effort: effort, Provider: config.ModelProvider, Cloud: config.UsingCloud(), RuntimeMode: config.RuntimeMode, PlanEffort: string(config.PlanEffort), PlanMode: config.DefaultPlanMode}
	h.Config = config
	targetModel, err := h.model(ctx, model, effort)
	if err != nil {
		return nil, err
	}
	store := session.New(config.Home, meta)
	defer store.Close()
	if _, err := core.NewSession(ctx, core.NewAgent(targetModel), store); err != nil {
		return nil, err
	}
	return store.Meta().Summary(), nil
}

func runtimeName(mode string) string {
	if mode == "standard" {
		return ""
	}
	return mode
}

func (c *Conversation) wakeSession(ctx context.Context, target string) error {
	home := c.Host.Config.Home
	store, err := session.OpenTarget(ctx, home, target)
	if err != nil {
		return err
	}
	ws, err := ResolveWorkspace(store.Meta().Cwd)
	if err != nil {
		return errors.Join(err, store.Close())
	}
	// The target must not inherit the sender's tool limits, Plan mode, model
	// overrides, editor transport, project state or cancellation lifetime.
	h := c.sessionHost()
	_, err = h.Open(context.Background(), ws, store, nil)
	return err
}

func (c *Conversation) readSession(ctx context.Context, op string, in sessiontool.Input) (any, error) {
	home := c.Host.Config.Home
	meta, err := session.InspectSession(ctx, home, in.ID)
	if err != nil {
		return nil, err
	}
	state := "idle"
	switch {
	case meta.ActiveRun != "":
		state = "running"
	case len(meta.Pending) > 0:
		state = "waiting_for_input"
	case meta.PendingPlan != nil:
		state = "waiting_for_approval"
	case meta.Archived:
		state = "archived"
	}
	out := map[string]any{"id": meta.ID, "state": state, "turn_id": meta.ActiveRun}
	if op == "config" {
		out["cwd"], out["model_alias"], out["reasoning_effort"] = meta.Cwd, meta.Model, meta.Effort
		out["runtime_mode"], out["plan_mode"], out["archived"] = meta.RuntimeMode, meta.PlanMode, meta.Archived
		out["pending_questions"] = meta.Pending
		out["pending_plan"] = sessionPlanDetails(meta.PendingPlan, true)
		out["plan"] = sessionPlanDetails(meta.Plan, false)
		return out, nil
	}
	before := int(in.Before)
	if before == 0 {
		before = -1
	}
	_, turns, next, err := session.HistoryPage(ctx, home, in.ID, before)
	if err != nil {
		return nil, err
	}
	answers := make([]map[string]any, 0, len(turns))
	for _, turn := range turns {
		if turn.Status != "completed" || turn.Internal {
			continue
		}
		for _, cell := range slices.Backward(turn.Cells) {
			if cell.Kind != "assistant" && cell.Kind != session.ProposedPlanKind {
				continue
			}
			source, request := sessionRequester(turn.Prompt)
			answers = append(answers, map[string]any{"turn_id": turn.ID, "request": request, "source": source, "status": turn.Status, "created_at": turn.FinishedAt, "text": cell.Text})
			break
		}
	}
	out["answers"] = answers
	if next > 0 {
		out["next_before"] = next
	}
	return out, nil
}

func sessionRequester(prompt string) (string, string) {
	header, request, ok := strings.Cut(prompt, "\n")
	if ok && strings.HasPrefix(header, "[session=") {
		source, _, closed := strings.Cut(strings.TrimPrefix(header, "[session="), "]")
		if closed && session.ValidID(source) {
			return source, request
		}
	}
	return "user", prompt
}

func sessionPlanDetails(p *session.Plan, pending bool) any {
	if p == nil {
		return nil
	}
	actions := []string{}
	if pending {
		actions = []string{"approve", "revise", "discard"}
	} else if p.Unfinished() {
		actions = []string{"resume", "discard"}
	}
	return map[string]any{"message_id": p.ID, "summary": p.Summary, "objective": p.Objective, "state": p.Status, "actions": actions}
}

func (c *Conversation) receiveSessionRequests() {
	ctx := c.lifetime
	temporary := c.Host.temporarySession
	defer func() {
		close(c.deliveryDone)
		if temporary {
			_ = c.Close()
		}
	}()
	ticker := time.NewTicker(sessionPollInterval)
	defer ticker.Stop()
	for ctx.Err() == nil {
		request, err := c.Store.ClaimSessionRequest(ctx)
		if err != nil && ctx.Err() != nil {
			return
		}
		if request != nil {
			var in sessiontool.Input
			var result any
			err = json.Unmarshal(request.Input, &in)
			if err == nil {
				result, err = c.handleSessionRequest(ctx, request.Operation, request.Source, request.RequestID, in)
			}
			if saveErr := c.Store.CompleteSessionRequest(context.WithoutCancel(ctx), request.ID, result, err); saveErr != nil {
				continue
			}
			if err == nil && (request.Operation == "remove" || temporary && in.Cwd != nil) {
				return
			}
			continue
		}
		if temporary && c.sessionIdle(ctx) {
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (c *Conversation) activeSessionRun() *core.Run {
	c.sessionMu.RLock()
	defer c.sessionMu.RUnlock()
	return c.Session.Active()
}

func (c *Conversation) sessionIdle(ctx context.Context) bool {
	if c.activeSessionRun() != nil {
		return false
	}
	tasks, err := c.backend.List(ctx)
	if err != nil {
		return false
	}
	for _, task := range tasks {
		if task.Status == "starting" || task.Status == "running" {
			return false
		}
	}
	return true
}

func (c *Conversation) handleSessionRequest(ctx context.Context, op, source, request string, in sessiontool.Input) (any, error) {
	meta := c.Store.Meta()
	if meta.ID != in.ID || meta.Archived && op != "archive" {
		return nil, errs.ErrConflict
	}
	if meta.Cwd != c.Workspace.Cwd && (op == "send" || op == "queue" && in.QueueAction != "") {
		return nil, errors.New("reopen the target session to use its updated working directory")
	}
	switch op {
	case "send":
		return c.sendSessionInput(ctx, source, in)
	case "stop":
		if run := c.activeSessionRun(); run != nil {
			if in.TurnID != "" && run.ID != in.TurnID {
				return nil, errs.ErrConflict
			}
			run.Cancel()
		}
		return map[string]any{"id": in.ID, "status": "stopped"}, nil
	case "queue":
		return c.changeSessionQueue(ctx, in)
	case "configure":
		return c.configureSession(ctx, in)
	case "archive":
		if in.Archived == nil {
			return nil, errors.New("specify archived")
		}
		if err := c.Store.ConfigureSession("", "", "", in.Archived); err != nil {
			return nil, err
		}
		return c.Store.Meta().Summary(), nil
	case "remove":
		return map[string]any{"id": in.ID, "status": "deleted"}, c.Store.DeleteSession(ctx, request)
	}
	return nil, errors.New("unknown session operation")
}

func (c *Conversation) configureSession(ctx context.Context, in sessiontool.Input) (any, error) {
	if in.Pinned != nil {
		return nil, errors.New("pinning is available in Cloud")
	}
	if c.activeSessionRun() != nil {
		return nil, errs.ErrBusy
	}
	var ws Workspace
	if in.Cwd != nil {
		path := *in.Cwd
		if !filepath.IsAbs(path) {
			path = filepath.Join(c.Workspace.Cwd, path)
		}
		var err error
		ws, err = ResolveWorkspace(path)
		if err != nil {
			return nil, err
		}
	}
	if in.ModelAlias != nil || in.Effort != nil || in.RuntimeMode != nil {
		sel := c.Store.Meta().Selection()
		if in.ModelAlias != nil {
			sel.Model = *in.ModelAlias
		}
		if in.Effort != nil {
			sel.Effort = *in.Effort
		}
		if in.RuntimeMode != nil {
			sel.RuntimeMode = runtimeName(*in.RuntimeMode)
		}
		if err := c.ApplySelection(ctx, sel); err != nil {
			return nil, err
		}
	}
	if in.PlanMode != nil {
		if err := c.SetPlanMode(*in.PlanMode); err != nil {
			return nil, err
		}
	}
	if err := c.Store.ConfigureSession(in.Title, ws.Root, ws.Cwd, nil); err != nil {
		return nil, err
	}
	result := map[string]any{"session": c.Store.Meta().Summary()}
	if ws.Cwd != "" && ws.Cwd != c.Workspace.Cwd && !c.Host.temporarySession {
		result["reopen_required"] = true
	}
	return result, nil
}
