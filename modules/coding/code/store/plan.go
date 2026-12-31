package code

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"time"

	ent "clara/ent/code"
	entsession "clara/ent/code/session"
	plantool "clara/pkg/tool/plan"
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
	Converted                              bool   `json:",omitempty"`
	DurationMS                             *int64 `json:",omitempty"`
	runningSince                           time.Time
}

func (p *Plan) ExecutionDuration(now time.Time) time.Duration {
	var elapsed time.Duration
	if p.DurationMS != nil {
		elapsed = time.Duration(*p.DurationMS) * time.Millisecond
	}
	if !p.runningSince.IsZero() {
		elapsed += max(0, now.Sub(p.runningSince))
	}
	return elapsed
}

// Persist only worked time. The monotonic clock belongs to the current process.
func (d *sessionData) checkpointPlan(now time.Time) {
	p := d.Meta.Plan
	if p == nil {
		return
	}
	running := d.Active != nil && d.Active.PlanID == p.ID && !d.Active.planSleeping &&
		p.Status != PlanPaused && p.Status != PlanStopped
	if !running && p.runningSince.IsZero() {
		return
	}
	plan := *p
	elapsed := plan.ExecutionDuration(now)
	plan.DurationMS = new(elapsed.Milliseconds())
	plan.runningSince = time.Time{}
	if running {
		plan.runningSince = now.Add(-(elapsed % time.Millisecond))
	}
	d.Meta.Plan = &plan
}

func (p *Plan) Unfinished() bool {
	return p != nil && (p.Status == PlanActive || p.Status == PlanPaused || p.Status == PlanBlocked)
}

// The sorted positions belong to a session, while turns can be shared by forks.
// Never mutate a published slice in place.
type convertedPlans []int

func (m *Meta) keepConvertedPlans(count int) {
	if m.ConvertedPlans == nil {
		return
	}
	positions := *m.ConvertedPlans
	n, _ := slices.BinarySearch(positions, count)
	if n == 0 {
		m.ConvertedPlans = nil
	} else if n < len(positions) {
		m.ConvertedPlans = new(positions[:n:n])
	}
}

func (m *Meta) convertedPlan(index int) bool {
	if m.ConvertedPlans == nil {
		return false
	}
	_, found := slices.BinarySearch(*m.ConvertedPlans, index)
	return found
}

func (m *Meta) applyConvertedPlan(turn *Turn, index int) {
	if !m.convertedPlan(index) {
		return
	}
	i, text := turn.planCandidate()
	if text != "" {
		turn.Cells[i].Kind = ProposedPlanKind
		turn.PlanDocument = text
	}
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
		d.PlanSteps = plantool.State{}
	} else if d.Meta.PendingPlan != nil || !d.Meta.Plan.Unfinished() || d.Meta.Plan.ID != plan.ID {
		return errs.ErrConflict
	} else {
		plan.DurationMS = d.Meta.Plan.DurationMS
	}
	plan.Status, plan.Summary = PlanActive, ""
	plan.runningSince = d.Active.started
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

func (turn Turn) planCandidate() (int, string) {
	if !turn.Planning || turn.Internal || turn.Status != "completed" || turn.PlanDocument != "" {
		return -1, ""
	}
	for i, cell := range slices.Backward(turn.Cells) {
		if cell.Kind != "assistant" {
			continue
		}
		prefix, truncated := strings.CutSuffix(cell.Text, displayTruncatedSuffix)
		if turn.PlanCandidate != nil {
			text := *turn.PlanCandidate
			if strings.TrimSpace(text) == "" || !strings.HasPrefix(strings.Trim(text, "\r\n"), prefix) {
				break
			}
			return i, text
		}
		// Old turns have only display cells. Never promote a truncated excerpt.
		if truncated || turn.Bytes >= maxDisplayBytes || strings.TrimSpace(cell.Text) == "" || turnProposal(turn) != "" {
			break
		}
		return i, cell.Text
	}
	return -1, ""
}

// ProposePlan promotes the latest completed planning reply without rewriting
// its model messages or the underlying transcript shared by other sessions.
func (s *Store) ProposePlan(ctx context.Context) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	next := s.data
	if next.Active != nil {
		return "", errs.ErrBusy
	}
	meta := &next.Meta
	index := len(next.Turns) - 1
	if s.db == nil || index < 0 || meta.PlanMode == nil || !*meta.PlanMode || meta.PendingPlan != nil || meta.convertedPlan(index) {
		return "", errs.ErrConflict
	}
	turn, err := s.readTurn(ctx, s.db.Turn, next.Turns[index])
	if err != nil {
		return "", err
	}
	i, document := turn.planCandidate()
	if document == "" || i != len(turn.Cells)-1 {
		return "", errs.ErrConflict
	}
	var positions convertedPlans
	if meta.ConvertedPlans != nil {
		positions = slices.Clone(*meta.ConvertedPlans)
	}
	meta.ConvertedPlans = new(append(positions, index))
	meta.PlanWorkflowInitialized = true
	meta.setPendingPlan(turn)
	meta.PendingPlan.Converted = true
	if err := s.saveCheckpoint(ctx, next, false, turnChanges{}); err != nil {
		return "", err
	}
	return document, nil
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
	if !next.Meta.Plan.Unfinished() || next.Meta.Plan.ID != id {
		return false, errs.ErrConflict
	}
	plan := *next.Meta.Plan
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
	var document string
	if plan.Converted {
		_, document = turn.planCandidate()
	} else {
		document = turnProposal(turn)
	}
	if document == "" {
		return Plan{}, "", errs.ErrConflict
	}
	return *plan, document, nil
}

func (s *Store) TrackedPlan(id string) (Plan, plantool.State, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.data.Meta.Plan == nil || s.data.Meta.Plan.ID != id {
		return Plan{}, plantool.State{}, false
	}
	checklist := s.data.PlanSteps
	checklist.Steps = append([]plantool.Step(nil), checklist.Steps...)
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

func (s *Store) UpdateTrackedPlan(ctx context.Context, id string, update plantool.Update) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	next := s.data
	if next.Meta.Plan == nil || next.Meta.Plan.ID != id || next.Meta.Plan.Status != PlanActive ||
		next.Active == nil || next.Active.PlanID != id {
		return errs.ErrConflict
	}
	checklist, err := plantool.Validate(next.PlanSteps, update)
	if err != nil {
		return err
	}
	next.PlanSteps = checklist
	if update.Outcome != "" {
		plan := *next.Meta.Plan
		plan.Status, plan.Summary = update.Outcome, strings.TrimSpace(update.Summary)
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
