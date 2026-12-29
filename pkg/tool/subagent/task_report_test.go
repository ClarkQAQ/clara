package subagent

import (
	"context"
	"errors"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"clara/pkg/core"
	"clara/pkg/model"
	toolapi "clara/pkg/tool"
	"clara/pkg/tool/internal/tooltest"
)

func TestTaskRevisionsAndReviewWithoutTrace(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	ready := make(chan bool, 1)
	resume := make(chan bool)
	var last string
	manager := NewManager(func(_ context.Context, spec Spec, _ *Scope) (Setup, error) {
		return Setup{Model: tooltest.TextModel{Reply: func(ctx context.Context, call model.Call) (string, error) {
			if spec.Name == "login" {
				var text strings.Builder
				for _, message := range call.Prompt {
					for _, part := range message.Content {
						if p, ok := model.AsMessagePart[model.TextPart](part); ok {
							text.WriteString(p.Text)
						}
					}
				}
				if last == "" {
					ready <- true
					select {
					case <-resume:
					case <-ctx.Done():
						return "", ctx.Err()
					}
				}
				last = text.String()
			}
			return "done", nil
		}}}, nil
	}, 2, 1)
	scope := manager.Scope(ctx, "", ScopeOptions{ResolveSource: func(_ context.Context, ref DecisionSource) (DecisionQuote, error) {
		return DecisionQuote{DecisionSource: ref, Role: "user", Owner: "owner", Text: "Login only"}, nil
	}})
	defer scope.Close(t.Context())
	for _, name := range []string{"login", "other"} {
		if _, err := scope.Spawn(ctx, Spec{Name: name, Role: "general", Message: "Inspect login and registration", Acceptance: []string{"verified"}}); err != nil {
			t.Fatal(err)
		}
	}
	select {
	case <-ready:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	correction := context.WithValue(ctx, instructionKey{}, taskInstruction{Sources: []DecisionSource{{Message: "#2", Kind: "correction"}}})
	for _, msg := range []string{"Narrow scope", "Check test"} {
		if err := scope.Send(correction, "login", msg, false); err != nil {
			t.Fatal(err)
		}
	}
	all, _ := scope.List(ctx)
	for _, item := range all {
		if item.Name == "login" && (item.ReceivedRevision != 3 || item.ConsumedRevision != 1 || !slices.Equal(item.Unconsumed, []int64{2, 3})) {
			t.Fatalf("in-flight %+v", item)
		}
		if item.Name == "other" && item.ReceivedRevision != 1 {
			t.Fatalf("unrelated revision %+v", item)
		}
	}
	close(resume)
	got, err := scope.Wait(ctx, "login", time.Second)
	if err != nil || got.ConsumedRevision != 3 || got.Report == nil || got.Report.Review != "pending" || !strings.Contains(last, "Login only") || !strings.Contains(last, "Check test") {
		t.Fatalf("result %+v %v", got, err)
	}
	review := Review{ReportID: got.Report.ID, Verdict: "passed", Checks: []Check{{Criterion: "verified", Outcome: "unverified", Evidence: "missing"}}}
	if _, err := scope.Review(ctx, "login", review); err == nil {
		t.Fatal("unchecked result passed")
	}
	review.Verdict = "needs_work"
	if _, err := scope.Review(ctx, "login", review); err != nil {
		t.Fatal(err)
	}
	repair := context.WithValue(ctx, instructionKey{}, taskInstruction{Rework: review.ReportID})
	if err := scope.Send(repair, "login", "Check missing test", true); err != nil {
		t.Fatal(err)
	}
	if err := scope.Send(repair, "login", "Check missing test", true); err == nil {
		t.Fatal("duplicate repair")
	}
	fixed, err := scope.Wait(ctx, "login", time.Second)
	if err != nil || fixed.ConsumedRevision != 4 || fixed.Report == nil || fixed.Report.ID == got.Report.ID {
		t.Fatalf("repair %+v %v", fixed, err)
	}
	if _, err := scope.Review(ctx, "login", review); err == nil || !strings.Contains(err.Error(), "clara__subagent__wait") {
		t.Fatalf("stale verdict did not identify the report source: %v", err)
	}
	review = Review{ReportID: fixed.Report.ID, Verdict: "passed", Checks: []Check{{Criterion: "verified", Outcome: "passed", Evidence: "Review complete"}}}
	if _, err := scope.Review(ctx, "login", review); err != nil {
		t.Fatal(err)
	}
}

func TestACPTaskReportsUndeliveredCorrections(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	backend := NewACPBackend(map[string]core.ACPExternalConfig{"remote": {Command: os.Args[0], Args: []string{"-test.run=^TestACPTaskAnnouncesOnlyPlanModeChanges$"}, Env: map[string]string{"CLARA_TEST_ACP_PROMPT_ECHO": "1"}, Cwd: t.TempDir()}}, 1)
	resume := make(chan struct{})
	backend.Event = func(ctx context.Context, event Event) error {
		if event.Kind == "started" {
			select {
			case <-resume:
				return errors.New("initial request failed")
			case <-ctx.Done():
				return ctx.Err()
			}
		}
		return nil
	}
	task, err := backend.Spawn(ctx, Spec{Name: "remote", Role: "remote", Message: "Start."})
	if err != nil {
		t.Fatal(err)
	}
	defer backend.CloseTask(ctx, task.ID)
	if err := backend.Send(ctx, task.ID, "Only login.", false); err != nil {
		t.Fatal(err)
	}
	close(resume)
	got, err := backend.Wait(ctx, task.ID, 8*time.Second)
	if err != nil || got.Status != "failed" || got.ConsumedRevision != 0 || !slices.Equal(got.Unconsumed, []int64{1, 2}) {
		t.Fatalf("failed %+v %v", got, err)
	}
	backend.mu.Lock()
	backend.tasks[task.ID].trace = nil
	backend.mu.Unlock()
	if err := backend.Send(ctx, task.ID, "After checking, only login.", true); err != nil {
		t.Fatal(err)
	}
	got, err = backend.Wait(ctx, task.ID, 8*time.Second)
	if err != nil || got.Status != "completed" || got.ConsumedRevision != 3 || !slices.Equal(got.Unconfirmed, []int64{1, 2}) || strings.Contains(got.Result, "Only login.") {
		t.Fatalf("new prompt %+v %v", got, err)
	}
}

func TestTaskMechanicalEvidence(t *testing.T) {
	for _, test := range []struct {
		tool, output, kind string
		pass               bool
	}{
		{"read", "text", "file", true},
		{"read", "passed", "test", false},
		{"shell", "Exit 0\nverified", "test", true},
		{"shell", "Exit 1\nExit 0\n", "test", false},
		{"shell", "Command timed out. Output may be incomplete.\nExit 0\n", "test", false},
		{"shell", "Exit 0\n", "format", true},
	} {
		receipt := core.ScriptReceipt{ID: "check", Name: test.tool, Text: test.output}
		meta := model.WithResponseMetadata(toolapi.Result{}, core.ScriptMetadata{Complete: true, Calls: []core.ScriptReceipt{receipt}})
		observed := ObservedChecks([]model.Message{
			{Role: model.MessageRoleAssistant, Content: []model.MessagePart{model.ToolCallPart{ToolName: test.tool, ToolCallID: "check"}}},
			{Role: model.MessageRoleTool, Content: []model.MessagePart{model.ToolResultPart{ToolCallID: "check", Output: model.ToolResultOutputContentText{Text: test.output}}}},
		})
		nested := ObservedChecks([]model.Message{
			{Role: model.MessageRoleTool, Content: []model.MessagePart{model.ToolResultPart{ToolCallID: "script", ClientMetadata: meta.Metadata}}},
		})
		if !slices.Equal(nested, observed) {
			t.Fatalf("script checks %v differ from direct checks %v", nested, observed)
		}
		review := Review{ReportID: "result", Verdict: "passed", Checks: []Check{{Kind: test.kind, Criterion: "check", CallID: "check", Outcome: "passed", Evidence: "checked"}}}
		if err := review.Validate([]string{"check"}, true, observed...); (err == nil) != test.pass {
			t.Fatalf("%+v: %v, %+v", test, err, observed)
		}
		if err := review.Validate([]string{"check"}, true); err == nil {
			t.Fatal("unobserved evidence accepted")
		}
	}
}

func TestTaskSourceRejectsUnconfirmedDecisions(t *testing.T) {
	assistant := func(_ context.Context, src DecisionSource) (DecisionQuote, error) {
		return DecisionQuote{DecisionSource: src, Role: "assistant", Text: "A suggestion"}, nil
	}
	for _, kind := range []string{"proposal", "question", "decision", "correction"} {
		_, err := ResolveSources(t.Context(), []DecisionSource{{Kind: kind, Message: "a"}}, assistant)
		if (err == nil) != (kind == "proposal" || kind == "question") {
			t.Fatalf("%s: %v", kind, err)
		}
	}
}

func TestTaskCancelledRevisionsRemainUnconfirmed(t *testing.T) {
	i := Info{Status: "cancelled", ReceivedRevision: 2, Unconsumed: []int64{1, 2}}
	if _, err := i.revise(Assignment{Goal: "resume"}); err != nil {
		t.Fatal(err)
	}
	i.consume(3)
	i.Status = "completed"
	i.finishReport(t.Context(), "done")
	if i.Status != "completed" || !slices.Equal(i.Unconfirmed, []int64{1, 2}) {
		t.Fatalf("resumed task %+v", i)
	}
}

func TestTaskEvidenceOrigin(t *testing.T) {
	call := model.ToolCallPart{ToolName: "read", ToolCallID: "check"}
	result := model.ToolResultPart{ToolCallID: "check", Output: model.ToolResultOutputContentText{Text: "read"}}
	history := []model.Message{
		{Role: model.MessageRoleAssistant, Content: []model.MessagePart{&call}},
		{Role: model.MessageRoleTool, Content: []model.MessagePart{&result}},
	}
	observed := ObservedChecks(history)
	check := Check{Kind: "file", CallID: "check", Outcome: "passed"}
	if len(observed) != 1 || check.verify(append(observed, observed...)) == nil {
		t.Fatal("ambiguous call accepted")
	}
	info := Info{Status: "completed", Acceptance: []string{"file"}}
	info.priorChecks = priorChecks(func() []model.Message { return history })
	info.finishReport(t.Context(), "done")
	check.Criterion, check.Evidence = "file", "verified"
	review := Review{ReportID: info.Report.ID, Verdict: "passed", Checks: []Check{check}}
	if info.review(review, slices.Clone(observed)) == nil {
		t.Fatal("parent evidence from before the revision accepted")
	}
	review.Checks[0].CallID, observed[0].CallID = "fresh", "fresh"
	if err := info.review(review, observed); err != nil {
		t.Fatal(err)
	}
	for _, mutate := range []func(){
		func() { history[1].Role = model.MessageRoleUser },
		func() { history[1].Role = model.MessageRoleTool; call.ProviderExecuted = true },
		func() { call.ProviderExecuted = false; result.ProviderExecuted = true },
	} {
		mutate()
		if len(ObservedChecks(history)) != 0 {
			t.Fatal("non-host receipt accepted")
		}
	}
}
