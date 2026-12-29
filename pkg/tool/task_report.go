package tool

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"unicode/utf8"

	"clara/pkg/core"
	"clara/pkg/model"
	"clara/pkg/util/errs"
	"clara/pkg/util/id"
)

// DecisionSource selects a visible message in the host's current conversation.
type DecisionSource struct {
	Message string `json:"message" description:"Cloud message reference such as #42, or Code turnId:sequence in this session."`
	Kind    string `json:"kind" enum:"proposal,decision,correction,question"`
}

type DecisionQuote struct {
	DecisionSource
	Owner string `json:"owner"`
	Role  string `json:"role"`
	Text  string `json:"text"`
}

type SourceResolver func(context.Context, DecisionSource) (DecisionQuote, error)

func ResolveSources(ctx context.Context, refs []DecisionSource, resolve SourceResolver) ([]DecisionQuote, error) {
	var quotes []DecisionQuote
	for _, ref := range refs {
		if resolve == nil || ref.Message == "" || !slices.Contains([]string{"proposal", "decision", "correction", "question"}, ref.Kind) {
			return nil, errors.New("select a source and its decision kind from the current conversation")
		}
		q, err := resolve(ctx, ref)
		if err != nil {
			return nil, err
		}
		if (ref.Kind == "decision" || ref.Kind == "correction") && q.Role != "user" && q.Role != "channel" {
			return nil, errors.New("a decision or correction must come from the user")
		}
		quotes = append(quotes, q)
	}
	return quotes, nil
}

// Assignment keeps the coordinator's instructions separate from verbatim sources.
type Assignment struct {
	Goal       string          `json:"goal"`
	Sources    []DecisionQuote `json:"sources,omitempty"`
	Acceptance []string        `json:"acceptance,omitempty"`
	Project    string          `json:"project,omitempty"`
	Supersedes string          `json:"supersedes,omitempty"`
	Revision   int64           `json:"revision,omitempty"`
}

func (a Assignment) Prompt() string {
	if len(a.Sources) == 0 && len(a.Acceptance) == 0 && a.Supersedes == "" {
		return a.Goal
	}
	data, _ := json.Marshal(a)
	return "Delegated assignment. Keep proposals and open questions distinct from user decisions. Follow the latest applicable corrections. Preserve confirmed prior work and verify unknown outcomes before acting. Report evidence, failures and unchecked items for each acceptance criterion.\n" + string(data)
}

type TaskCheck struct {
	Kind      string `json:"kind,omitempty" enum:"content,file,format,test" description:"Use content for a semantic judgment. Passing file, format and test checks require an observed call_id."`
	CallID    string `json:"call_id,omitempty" description:"Cite a successful read or shell call from the reported work or your own verification."`
	Criterion string `json:"criterion" description:"Exact assigned acceptance criterion."`
	Outcome   string `json:"outcome" enum:"passed,failed,unverified"`
	Evidence  string `json:"evidence" description:"Observed file, format or test result, or concrete reason it could not be checked."`
}

type TaskReview struct {
	ReportID string      `json:"report_id" description:"Exact pending report.id from the target."`
	Verdict  string      `json:"verdict" enum:"passed,needs_work"`
	Checks   []TaskCheck `json:"checks" minItems:"1" description:"One check per assigned acceptance criterion, in order."`
}

func (r TaskReview) Validate(criteria []string, completed bool, observed ...TaskObservation) error {
	if r.ReportID == "" {
		return errors.New("review.report_id must match the pending report.id")
	}
	if len(criteria) == 0 || len(criteria) != len(r.Checks) {
		return errors.New("provide exactly one check per acceptance criterion")
	}
	missing := false
	for i, check := range r.Checks {
		if check.Criterion != criteria[i] || strings.TrimSpace(check.Evidence) == "" || !slices.Contains([]string{"passed", "failed", "unverified"}, check.Outcome) {
			return errors.New("check the assigned criteria in order, with evidence for each")
		}
		if err := check.verify(observed); err != nil {
			return err
		}
		missing = missing || check.Outcome != "passed"
	}
	if (r.Verdict != "needs_work" || !missing) && (r.Verdict != "passed" || missing || !completed) {
		return errors.New("passing requires completed execution and evidence for every criterion; identify gaps for needs_work")
	}
	return nil
}

type TaskReport struct {
	Observations []TaskObservation `json:"observations,omitempty"`
	ID           string            `json:"id"`
	Conclusion   string            `json:"conclusion,omitempty"`
	Review       string            `json:"review,omitempty"`
	Checks       []TaskCheck       `json:"checks,omitempty"`
}

// ReportConclusion preserves the end of a long report even when the first page omits it.
func ReportConclusion(text string, size int) string {
	text = strings.TrimSpace(text)
	if i := strings.LastIndexByte(text, '\n'); i >= 0 {
		text = text[i+1:]
	}
	if len(text) <= size {
		return text
	}
	start := len(text) - size
	for start < len(text) && !utf8.RuneStart(text[start]) {
		start++
	}
	return "…" + text[start:]
}

func (i *TaskInfo) receive() int64 {
	i.ReceivedRevision++
	i.Unconsumed = append(slices.Clone(i.Unconsumed), i.ReceivedRevision)
	i.Report = nil
	return i.ReceivedRevision
}

func (i *TaskInfo) consume(rev int64) {
	if j := slices.Index(i.Unconsumed, rev); j >= 0 {
		i.Unconsumed = slices.Delete(slices.Clone(i.Unconsumed), j, j+1)
		i.ConsumedRevision = max(i.ConsumedRevision, rev)
	}
}

func (i *TaskInfo) finishReport(ctx context.Context, text string) {
	if len(i.Unconsumed) != 0 && i.Status == "completed" {
		i.Status, i.Error = "failed", "Some accepted instructions did not reach the model. Reconcile them before continuing."
	}
	r := &TaskReport{ID: id.New("report")}
	if i.paged || len(i.Acceptance) != 0 || i.Status != "completed" {
		r.Conclusion = ReportConclusion(text, core.ToolLimitsFrom(ctx).OutputBytes)
	}
	if len(i.Acceptance) != 0 {
		r.Review = "pending"
		if i.Status == "cancelled" {
			r.Review = "expired"
		}
		for _, item := range i.Acceptance {
			r.Checks = append(r.Checks, TaskCheck{Criterion: item, Outcome: "unverified"})
		}
	}
	i.Report = r
}

// Do not credit checks from the parent transcript before this revision.
func priorChecks(history func() []model.Message) map[string]bool {
	if history == nil {
		return nil
	}
	prior := make(map[string]bool)
	for _, check := range ObservedChecks(history()) {
		prior[check.CallID] = true
	}
	return prior
}

func (i *TaskInfo) review(r TaskReview, observed []TaskObservation) error {
	if i.Status == "starting" || i.Report == nil || i.Report.ID != r.ReportID || i.Report.Review != "pending" {
		return errs.Wrap(errs.CodeConflict, "review.report_id must match the current pending report.id from list_agents", errs.ErrConflict)
	}
	observed = slices.DeleteFunc(observed, func(obs TaskObservation) bool { return i.priorChecks[obs.CallID] })
	if err := r.Validate(i.Acceptance, i.Status == "completed" && len(i.Unconsumed) == 0, append(observed, i.Report.Observations...)...); err != nil {
		return err
	}
	next := *i.Report
	next.Review, next.Checks = r.Verdict, slices.Clone(r.Checks)
	i.Report = &next
	return nil
}

type TaskReviewer interface {
	Review(context.Context, string, TaskReview) (TaskInfo, error)
}

func (s *TaskScope) Review(ctx context.Context, target string, r TaskReview) (TaskInfo, error) {
	if err := ctx.Err(); err != nil {
		return TaskInfo{}, err
	}
	var observed []TaskObservation
	if s.options.History != nil {
		observed = ObservedChecks(s.options.History())
	}
	s.manager.mu.Lock()
	defer s.manager.mu.Unlock()
	e := s.lookupLocked(target)
	if e == nil {
		return TaskInfo{}, errs.ErrNotFound
	}
	if err := e.info.review(r, observed); err != nil {
		return TaskInfo{}, err
	}
	s.consumeLocked(e.info.ID)
	return e.info, nil
}

func (b *ACPTaskBackend) Review(ctx context.Context, target string, r TaskReview) (TaskInfo, error) {
	if err := ctx.Err(); err != nil {
		return TaskInfo{}, err
	}
	var observed []TaskObservation
	if b.History != nil {
		observed = ObservedChecks(b.History())
	}
	entry := b.lookup(target)
	b.mu.Lock()
	defer b.mu.Unlock()
	if entry == nil || entry.closed {
		return TaskInfo{}, errs.ErrNotFound
	}
	if err := entry.info.review(r, observed); err != nil {
		return TaskInfo{}, err
	}
	return entry.info, nil
}

type taskInstruction struct {
	Target     string           `json:"target" minLength:"1" description:"Existing task ID or name, or a supported recipient path."`
	Message    string           `json:"message" minLength:"1" description:"Non-empty instruction."`
	Sources    []DecisionSource `json:"sources,omitempty"`
	Acceptance []string         `json:"acceptance,omitempty" description:"Replace the acceptance criteria for this revision."`
	Rework     string           `json:"rework,omitempty" description:"Exact needs_work report ID for a single follow-up."`
}

type instructionKey struct{}

func taskAssignment(ctx context.Context, in taskInstruction, text string, acceptance []string, resolve SourceResolver) (Assignment, error) {
	quotes, err := ResolveSources(ctx, in.Sources, resolve)
	if err != nil {
		return Assignment{}, err
	}
	if len(in.Acceptance) > 0 {
		acceptance = in.Acceptance
	}
	if strings.TrimSpace(text) == "" {
		return Assignment{}, errors.New("task message is required")
	}
	for _, item := range acceptance {
		if strings.TrimSpace(item) == "" {
			return Assignment{}, errors.New("invalid empty acceptance criterion")
		}
	}
	return Assignment{Goal: text, Acceptance: slices.Clone(acceptance), Sources: quotes, Supersedes: in.Rework}, nil
}

func (i *TaskInfo) revise(a Assignment) (string, error) {
	if len(a.Acceptance) == 0 {
		a.Acceptance = i.Acceptance
	}
	if a.Supersedes != "" && (i.Report == nil || i.Report.ID != a.Supersedes || i.Report.Review != "needs_work") {
		return "", errs.Wrap(errs.CodeConflict, "rework must match the current needs_work report.id from list_agents", errs.ErrConflict)
	}
	if (i.Status == "failed" || i.Status == "cancelled") && len(i.Unconsumed) > 0 {
		i.Unconfirmed = append(slices.Clone(i.Unconfirmed), i.Unconsumed...)
		i.Unconsumed = nil
	}
	a.Revision = i.receive()
	i.Acceptance = a.Acceptance
	i.Sources = append(slices.Clone(i.Sources), a.Sources...)
	return a.Prompt(), nil
}
