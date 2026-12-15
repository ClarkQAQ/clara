package session

import (
	"context"
	"encoding/json"
	"strings"

	"clara/internal/session/internal/ent"
	entsession "clara/internal/session/internal/ent/session"
	"clara/pkg/tool"
	"clara/pkg/util/errs"
)

const (
	PlanAwaitingApproval = "awaiting_approval"
	PlanActive           = "active"
	PlanPaused           = "paused"
	PlanBlocked          = "blocked"
	PlanCompleted        = "completed"
	PlanStopped          = "stopped"
)

// Plan references the immutable document in its original planning turn.
type Plan struct {
	ID, Source, Status, Objective, Summary string
}

type PlanExecution struct {
	Plan              Plan
	Approval          bool
	ModeAfterApproval *bool
}

type planExecutionKey struct{}

func WithPlanExecution(ctx context.Context, execution PlanExecution) context.Context {
	return context.WithValue(ctx, planExecutionKey{}, execution)
}

func PlanExecutionFrom(ctx context.Context) (PlanExecution, bool) {
	execution, ok := ctx.Value(planExecutionKey{}).(PlanExecution)
	return execution, ok
}

func (d *sessionData) beginPlan(ctx context.Context) error {
	d.Meta.PlanWorkflowInitialized = true
	if d.Active.Planning {
		d.Meta.PendingPlan = nil
		if d.Meta.Plan != nil && d.Meta.Plan.Status == PlanActive {
			plan := *d.Meta.Plan
			plan.Status = PlanPaused
			d.Meta.Plan = &plan
		}
		return nil
	}
	execution, ok := ctx.Value(planExecutionKey{}).(PlanExecution)
	if !ok {
		return nil
	}
	plan := execution.Plan
	if execution.Approval {
		if d.Meta.PlanMode != nil && !*d.Meta.PlanMode {
			return errs.ErrConflict
		}
		if plan.Source == d.Meta.ID && (d.Meta.PendingPlan == nil || d.Meta.PendingPlan.ID != plan.ID) {
			return errs.ErrConflict
		}
		if plan.Source != d.Meta.ID && d.Meta.PendingPlan != nil {
			return errs.ErrConflict
		}
		if execution.ModeAfterApproval != nil {
			d.Meta.PlanMode = execution.ModeAfterApproval
		}
		d.Meta.PendingPlan = nil
		d.PlanSteps = tool.PlanState{}
	} else if d.Meta.PendingPlan != nil || d.Meta.Plan == nil || d.Meta.Plan.ID != plan.ID ||
		(d.Meta.Plan.Status != PlanPaused && d.Meta.Plan.Status != PlanBlocked && d.Meta.Plan.Status != PlanActive) {
		return errs.ErrConflict
	}
	plan.Status, plan.Summary = PlanActive, ""
	d.Meta.Plan = &plan
	d.Active.PlanID = plan.ID
	return nil
}

func (d *sessionData) finishPlan(turn Turn) {
	if turn.Planning && turn.Status == "completed" && turn.PlanDocument != "" {
		d.Meta.setPendingPlan(turn)
	}
	if turn.PlanID == "" || d.Meta.Plan == nil || d.Meta.Plan.ID != turn.PlanID || d.Meta.Plan.Status != PlanActive {
		return
	}
	plan := *d.Meta.Plan
	plan.Status = PlanPaused
	if turn.Status == "failed" {
		plan.Status = PlanBlocked
		plan.Summary = "Execution failed."
		if turn.Failure != nil && turn.Failure.Message != "" {
			plan.Summary = excerpt(turn.Failure.Message, 4096)
		}
	}
	d.Meta.Plan = &plan
}

func (m *Meta) adoptLegacyPlan(turn Turn) {
	if !m.PlanWorkflowInitialized && turnProposal(turn) != "" {
		m.setPendingPlan(turn)
	}
	m.PlanWorkflowInitialized = true
}

func (m *Meta) setPendingPlan(turn Turn) {
	objective := excerpt(strings.Join(strings.Fields(turn.Prompt), " "), 512)
	m.PendingPlan = &Plan{ID: turn.ID, Source: m.ID, Status: PlanAwaitingApproval, Objective: objective}
}

func turnProposal(turn Turn) string {
	if !turn.Planning || (turn.Status != "completed" && turn.Status != "") {
		return ""
	}
	if turn.PlanDocument != "" {
		return turn.PlanDocument
	}
	var source strings.Builder
	for _, cell := range turn.Cells {
		switch cell.Kind {
		case "assistant":
			source.WriteString(cell.Text)
			source.WriteByte('\n')
		case ProposedPlanKind:
			source.WriteString("<proposed_plan>\n")
			source.WriteString(cell.Text)
			source.WriteString("\n</proposed_plan>\n")
		case "error":
			return ""
		}
	}
	return CompletePlan(source.String())
}

func (s *Store) SetPlanMode(enabled bool) (paused bool, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	next := s.data
	if next.Meta.PlanMode != nil && *next.Meta.PlanMode == enabled {
		return false, nil
	}
	next.Meta.PlanMode = new(enabled)
	next.Meta.PlanWorkflowInitialized = true
	if !enabled && next.Meta.Plan != nil && next.Meta.Plan.Status == PlanActive {
		plan := *next.Meta.Plan
		plan.Status = PlanPaused
		next.Meta.Plan = &plan
		paused = next.Active != nil && next.Active.PlanID == plan.ID
	}
	return paused, s.commit(next)
}

func (s *Store) PausePlan() (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	next := s.data
	if next.Meta.Plan == nil || next.Meta.Plan.Status != PlanActive {
		return false, errs.ErrConflict
	}
	plan := *next.Meta.Plan
	plan.Status = PlanPaused
	next.Meta.Plan = &plan
	return next.Active != nil && next.Active.PlanID == plan.ID, s.commit(next)
}

func (s *Store) DiscardPlan(id string) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	next := s.data
	if next.Meta.PendingPlan != nil && next.Meta.PendingPlan.ID == id {
		next.Meta.PendingPlan = nil
		return false, s.commit(next)
	}
	if next.Meta.Plan == nil || next.Meta.Plan.ID != id {
		return false, errs.ErrConflict
	}
	plan := *next.Meta.Plan
	if plan.Status != PlanActive && plan.Status != PlanPaused && plan.Status != PlanBlocked {
		return false, errs.ErrConflict
	}
	plan.Status = PlanStopped
	next.Meta.Plan = &plan
	return next.Active != nil && next.Active.PlanID == id, s.commit(next)
}

func (s *Store) PlanDocument(ctx context.Context, id string, approval bool) (Plan, string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	plan := s.data.Meta.Plan
	if approval {
		plan = s.data.Meta.PendingPlan
	}
	if plan == nil || plan.ID != id || s.db == nil {
		return Plan{}, "", errs.ErrConflict
	}
	turn, err := s.readTurn(ctx, s.db.Turn, plan.ID)
	if err != nil {
		return Plan{}, "", err
	}
	document := turnProposal(turn)
	if document == "" {
		return Plan{}, "", errs.ErrConflict
	}
	return *plan, document, nil
}

func (s *Store) TrackedPlan(id string) (Plan, tool.PlanState, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.data.Meta.Plan == nil || s.data.Meta.Plan.ID != id {
		return Plan{}, tool.PlanState{}, false
	}
	checklist := s.data.PlanSteps
	checklist.Steps = append([]tool.PlanStep(nil), checklist.Steps...)
	return *s.data.Meta.Plan, checklist, true
}

func (s *Store) ReviewPlan(ctx context.Context, id, phase, detail string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	next := s.data
	if next.Meta.Plan == nil || next.Meta.Plan.ID != id || next.Active == nil || next.Active.PlanID != id {
		return errs.ErrConflict
	}
	plan := *next.Meta.Plan
	switch phase {
	case "needs_work", "waiting":
		plan.Status, plan.Summary = PlanActive, ""
	case "blocked":
		plan.Status, plan.Summary = PlanBlocked, detail
	default:
		return nil
	}
	next.Meta.Plan = &plan
	return s.saveCheckpoint(ctx, next, false, turnChanges{})
}

func (s *Store) UpdateTrackedPlan(ctx context.Context, id string, update tool.PlanUpdate) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	next := s.data
	if next.Meta.Plan == nil || next.Meta.Plan.ID != id || next.Meta.Plan.Status != PlanActive ||
		next.Active == nil || next.Active.PlanID != id {
		return errs.ErrConflict
	}
	checklist, err := tool.ValidatePlanUpdate(next.PlanSteps, update)
	if err != nil {
		return err
	}
	next.PlanSteps = checklist
	if update.Status != "" {
		plan := *next.Meta.Plan
		plan.Status, plan.Summary = update.Status, strings.TrimSpace(update.Summary)
		next.Meta.Plan = &plan
	}
	return s.saveCheckpoint(ctx, next, false, turnChanges{})
}

func consumeTransferredPlan(ctx context.Context, tx *ent.Tx, plan Plan) error {
	row, err := tx.Session.Query().Where(entsession.IDEQ(plan.Source)).Select(entsession.FieldMetadata).Only(ctx)
	if err != nil {
		return err
	}
	meta, err := decodeMeta(row.Metadata)
	if err != nil {
		return err
	}
	if meta.PendingPlan == nil || meta.PendingPlan.ID != plan.ID {
		return errs.ErrConflict
	}
	meta.PendingPlan = nil
	raw, err := json.Marshal(meta)
	if err != nil {
		return err
	}
	return tx.Session.UpdateOneID(plan.Source).SetMetadata(raw).Exec(ctx)
}
