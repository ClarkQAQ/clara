package agent

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	ent "clara/ent/cloud"
	"clara/ent/cloud/message"
	"clara/ent/cloud/residentevent"
	"clara/pkg/core"
	"clara/pkg/model"
	"clara/pkg/tool"
)

func receiveReports(t *testing.T, s *Service, j job) (job, *checkpoint) {
	t.Helper()
	ctx := t.Context()
	if err := s.Clara.promoteEvents(ctx); err != nil {
		t.Fatal(err)
	}
	next := nextJob(t, s, j.conversation)
	state, err := s.begin(ctx, next)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.receive(ctx, next, state); err != nil {
		t.Fatal(err)
	}
	return next, state
}

func finishReportTarget(t *testing.T, s *Service, target, answer string) {
	t.Helper()
	ctx := t.Context()
	j := nextJob(t, s, target)
	state, err := s.begin(ctx, j)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.receive(ctx, j, state); err != nil {
		t.Fatal(err)
	}
	state.Final = answer
	if _, err := s.complete(ctx, j, state); err != nil {
		t.Fatal(err)
	}
}

func TestDelegationReportDeliveryBatch(t *testing.T) {
	s := testService(t)
	ctx := t.Context()
	j, state := supervisorTest(t, s)
	c := ordinaryTest(t, s)
	first := dispatchTest(t, s, j, manageInput{ID: c.ID, Text: "check login", Acceptance: []string{"login"}})
	second := dispatchTest(t, s, j, manageInput{ID: c.ID, Text: "check registration", Acceptance: []string{"registration"}, Mode: "steer"})
	if _, err := s.complete(ctx, j, state); err != nil {
		t.Fatal(err)
	}
	long := strings.Repeat("long report\n", s.Blobs.Limits().OutputBytes/4) + "last failure"
	finishReportTarget(t, s, c.ID, long)
	one, two := callbackTest(t, s, first.ID), callbackTest(t, s, second.ID)
	if one.ReportID == two.ReportID || one.TurnID != two.TurnID || one.Review != "pending" || one.OutputRef == "" {
		t.Fatal("reports lost their distinct identities")
	}
	if err := s.Delete(ctx, "one", c.ID, false); err != nil {
		t.Fatal(err)
	}
	got, err := readReportOutput(ctx, s.DB.Client, j.conversation, one.OutputRef)
	if err != nil || got != long {
		t.Fatalf("snapshot after target deletion %d: %v", len(got), err)
	}
	if _, err := readReportOutput(ctx, s.DB.Client, c.ID, one.OutputRef); err == nil {
		t.Fatal("snapshot escaped the source conversation")
	}
	limits := core.ToolLimits{Store: conversationOutputs{db: s.DB, conversation: j.conversation}, OutputBytes: s.Blobs.Limits().OutputBytes}
	for offset := 0; offset < len(got); offset += limits.OutputBytes {
		page, err := tool.ReadOutput().Run(core.WithToolLimits(ctx, limits), model.ToolCall{ID: "page", Input: promptJSON(map[string]any{"ref": one.OutputRef, "offset": offset})})
		if err != nil || page.IsError || !strings.HasPrefix(page.Content, got[offset:min(offset+limits.OutputBytes, len(got))]) {
			t.Fatalf("page %d: %v", offset, err)
		}
	}
	parent, state := receiveReports(t, s, j)
	if err := s.Clara.checkReply(ctx, parent, state); err != nil || !strings.Contains(state.ReviewReminder, one.ReportID) || !strings.Contains(state.ReviewReminder, two.ReportID) {
		t.Fatalf("review reminder %q %v", state.ReviewReminder, err)
	}
	if prompted, err := s.Clara.remindReviews(ctx, parent, state); err != nil || prompted {
		t.Fatalf("repeated reminder %t %v", prompted, err)
	}
	if !strings.Contains(promptJSON(state.History), "last failure") || strings.Contains(promptJSON(state.History), "long report") {
		t.Fatal("input must surface the conclusion and preserve a separate paged body")
	}
	send := SendOutput{Text: "results", Channel: "web", ReportIDs: []string{one.ReportID, two.ReportID}}
	for i, ev := range []DelegationEvent{one, two} {
		report, err := s.readReport(ctx, parent, ev.ReportID)
		if err != nil || !report.Received || len(report.Deliveries) != 0 || report.Review != "pending" {
			t.Fatalf("pending report: %+v, %v", report, err)
		}
		review := &tool.TaskReview{ReportID: ev.ReportID, Verdict: "passed", Checks: []tool.TaskCheck{{Criterion: ev.Unverified[0], Outcome: "passed", Evidence: "Reviewed the recorded outcome"}}}
		for range 2 {
			if _, err := s.reviewReport(ctx, parent, ev.DispatchID, review); err != nil {
				t.Fatal(err)
			}
		}
		if i == 0 {
			if _, err := s.Clara.SendOutput(ctx, "one", j.conversation, parent.turn, "early", send); err == nil {
				t.Fatal("partially reviewed batch sent")
			}
			failed, err := s.readReport(ctx, parent, ev.ReportID)
			if err != nil || len(failed.Deliveries) != 0 {
				t.Fatal("failed batch retained a receipt")
			}
		}
	}
	for range 2 {
		if _, err := s.Clara.SendOutput(ctx, "one", j.conversation, parent.turn, "batch", send); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.Clara.SendOutput(ctx, "one", j.conversation, parent.turn, "duplicate", send); err == nil {
		t.Fatal("duplicate delivered")
	}
	send.Purpose = "attention"
	if _, err := s.Clara.SendOutput(ctx, "one", j.conversation, parent.turn, "batch", send); !errors.Is(err, ErrInvalid) {
		t.Fatalf("changed send replay: %v", err)
	}
	if _, err := s.Clara.SendOutput(ctx, "one", j.conversation, parent.turn, "notice", send); err != nil {
		t.Fatal(err)
	}
	if err := s.DB.Message.UpdateOneID(s.DB.Message.Query().Where(message.KeyEQ(outputMessageKey(parent.turn, "batch"))).OnlyIDX(ctx)).SetDeliveryState("confirmed").Exec(ctx); err != nil {
		t.Fatal(err)
	}
	for _, ev := range []DelegationEvent{one, two} {
		details, err := s.readReport(ctx, parent, ev.ReportID)
		if err != nil || details.Review != "passed" || len(details.Checks) != 1 || len(details.Deliveries) != 2 || details.Deliveries[0].State != "confirmed" || details.Deliveries[1].State != "delivered" {
			t.Fatalf("delivered: %+v %v", details, err)
		}
	}
	if err := s.DB.Write(ctx, func(tx *ent.Tx) error { return recoverReviews(ctx, tx, parent, "failed") }); err != nil {
		t.Fatal(err)
	}
	countTest(t, 0, s.DB.ResidentEvent.Query().Where(residentevent.KindEQ("delegation_review")))
	if _, err := s.complete(ctx, parent, state); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ControlClara(ctx, "one", j.conversation, "clear_messages"); err != nil {
		t.Fatal(err)
	}
	if _, err := readReportOutput(ctx, s.DB.Client, j.conversation, one.OutputRef); err == nil {
		t.Fatal("cleared output recovered")
	}
	countTest(t, 0, s.DB.DelegationReport.Query())
}

func TestDelegationRevisionAndRework(t *testing.T) {
	s := testService(t)
	ctx := t.Context()
	j, state := supervisorTest(t, s)
	c := ordinaryTest(t, s)
	source := s.DB.Message.Create().SetKey("original").SetConversationID(j.conversation).SetTurnID(j.turn).SetRole("user").SetBody("Login and registration").SetCreatedAt(now()).SaveX(ctx)
	in := manageInput{ID: c.ID, Action: "send", Text: "Do both", Acceptance: []string{"works"}, Sources: []tool.DecisionSource{{Message: messageReference(source), Kind: "decision"}}}
	first, err := s.dispatchMessage(ctx, j, "delegate", in)
	if err != nil {
		t.Fatal(err)
	}
	in.Acceptance = []string{"another"}
	if _, err := s.dispatchMessage(ctx, j, "delegate", in); !errors.Is(err, ErrInvalid) {
		t.Fatalf("changed criteria: %v", err)
	}
	update := s.DB.Message.Create().SetKey("correction").SetConversationID(j.conversation).SetTurnID(j.turn).SetRole("user").SetBody("Only login").SetCreatedAt(now()).SaveX(ctx)
	second := dispatchTest(t, s, j, manageInput{ID: c.ID, Text: "Limit scope", Sources: []tool.DecisionSource{{Message: messageReference(update), Kind: "correction"}}, Supersedes: first.ID})
	third := dispatchTest(t, s, j, manageInput{ID: c.ID, Text: "Verify login only", Supersedes: second.ID})
	if first.TurnID != second.TurnID || first.TurnID != third.TurnID {
		t.Fatalf("correction assignments detached: %+v %+v %+v", first, second, third)
	}
	if _, err := s.complete(ctx, j, state); err != nil {
		t.Fatal(err)
	}
	finishReportTarget(t, s, c.ID, "missing check")
	ev := callbackTest(t, s, third.ID)
	for _, prev := range []DispatchReceipt{first, second} {
		if old := callbackTest(t, s, prev.ID); old.Review != "expired" || old.Read {
			t.Fatalf("obsolete: %+v", old)
		}
	}
	if ev.Revision != 3 || !ev.Read {
		t.Fatalf("current: %+v", ev)
	}
	parent, _ := receiveReports(t, s, j)
	details, err := s.readReport(ctx, parent, ev.ReportID)
	if err != nil || len(details.Assignment.Sources) != 2 || details.Assignment.Sources[1].Text != "Only login" || details.Assignment.Sources[0].Message == first.MessageID {
		t.Fatalf("sources: %+v %v", details, err)
	}
	review := &tool.TaskReview{ReportID: ev.ReportID, Verdict: "needs_work", Checks: []tool.TaskCheck{{Criterion: "works", Outcome: "unverified", Evidence: "No test result"}}}
	if _, err := s.reviewReport(ctx, parent, "check", review); err != nil {
		t.Fatal(err)
	}
	rework := manageInput{Action: "send", ID: c.ID, Text: "Run the missing test", Supersedes: ev.DispatchID, Rework: ev.ReportID}
	fix, err := s.dispatchMessage(ctx, parent, "repair", rework)
	if err != nil {
		t.Fatal(err)
	}
	if replay, err := s.dispatchMessage(ctx, parent, "repair", rework); err != nil || replay.ID != fix.ID {
		t.Fatalf("rework replay %+v %v", replay, err)
	}
	if _, err := s.dispatchMessage(ctx, parent, "again", rework); !errors.Is(err, errStaleReport) {
		t.Fatalf("repeated rework: %v", err)
	}
	current, err := s.pendingReviews(ctx, parent.conversation)
	if err != nil || len(current) != 0 {
		t.Fatalf("stale reviews recovered %+v %v", current, err)
	}
}

func TestDelegationReviewInterruptionAndNewInput(t *testing.T) {
	s := testService(t)
	ctx := t.Context()
	j, state := supervisorTest(t, s)
	c := ordinaryTest(t, s)
	first := dispatchTest(t, s, j, manageInput{ID: c.ID, Text: "check login", Acceptance: []string{"login"}})
	if _, err := s.complete(ctx, j, state); err != nil {
		t.Fatal(err)
	}
	finishReportTarget(t, s, c.ID, "login done")
	ev := callbackTest(t, s, first.ID)
	parent, _ := receiveReports(t, s, j)
	for range 2 {
		if err := s.DB.Write(ctx, func(tx *ent.Tx) error { return recoverReviews(ctx, tx, parent, "interrupted") }); err != nil {
			t.Fatal(err)
		}
	}
	countTest(t, 1, s.DB.ResidentEvent.Query().Where(residentevent.KindEQ("delegation_review")))
	submitTest(t, s, j.conversation, "change login", "steer")
	review := &tool.TaskReview{ReportID: ev.ReportID, Verdict: "passed", Checks: []tool.TaskCheck{{Criterion: "login", Outcome: "passed", Evidence: "Login works"}}}
	if _, err := s.reviewReport(ctx, parent, "check", review); !errors.Is(err, errPendingInstructions) {
		t.Fatalf("new input did not block old verdict: %v", err)
	}
	if err := s.DB.Write(ctx, func(tx *ent.Tx) error { return recoverReviews(ctx, tx, parent, "stopped") }); err != nil {
		t.Fatal(err)
	}
	rows, err := s.pendingReviews(ctx, j.conversation)
	if err != nil || len(rows) > 0 {
		t.Fatalf("cancelled review: %+v %v", rows, err)
	}
}

func TestDelegationReportProjectMoveAndMissingFile(t *testing.T) {
	s := testService(t)
	ctx := t.Context()
	j, state := supervisorTest(t, s)
	c := ordinaryTest(t, s)
	d := dispatchTest(t, s, j, manageInput{ID: c.ID, Text: "generate output", Acceptance: []string{"report"}})
	if _, err := s.complete(ctx, j, state); err != nil {
		t.Fatal(err)
	}
	target := nextJob(t, s, c.ID)
	work, err := s.begin(ctx, target)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.receive(ctx, target, work); err != nil {
		t.Fatal(err)
	}
	if err := s.DB.Message.Create().SetKey("file").SetConversationID(c.ID).SetTurnID(target.turn).SetRole("assistant").SetBody("").SetAttachment(json.RawMessage(`{"path":"/missing.txt","name":"missing.txt"}`)).SetCreatedAt(now()).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	work.Final = "document prepared"
	if _, err := s.complete(ctx, target, work); err != nil {
		t.Fatal(err)
	}
	ev := callbackTest(t, s, d.ID)
	parent, _ := receiveReports(t, s, j)
	info, err := s.readReport(ctx, parent, ev.ReportID)
	if err != nil || len(info.Unavailable) != 1 || info.Unavailable[0] != "/missing.txt" {
		t.Fatalf("missing attachment %+v %v", info, err)
	}
	project := testProject(t, s, "moved")
	if _, err := s.MoveProjectConversation(ctx, "one", c.ID, project.ID, nil, SidebarOrder{}); err != nil {
		t.Fatal(err)
	}
	info, err = s.readReport(ctx, parent, ev.ReportID)
	if err != nil || info.Review != "expired" {
		t.Fatalf("moved %+v %v", info, err)
	}
	review := &tool.TaskReview{ReportID: ev.ReportID, Verdict: "passed", Checks: []tool.TaskCheck{{Criterion: "report", Outcome: "passed", Evidence: "read"}}}
	if _, err := s.reviewReport(ctx, parent, "moved", review); !errors.Is(err, errStaleReport) {
		t.Fatalf("moved verdict: %v", err)
	}
}

func TestDelegationReportLateSupersession(t *testing.T) {
	s := testService(t)
	ctx := t.Context()
	j, state := supervisorTest(t, s)
	c := ordinaryTest(t, s)
	first := dispatchTest(t, s, j, manageInput{ID: c.ID, Text: "check both", Acceptance: []string{"login"}})
	target := nextJob(t, s, c.ID)
	work, err := s.begin(ctx, target)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.receive(ctx, target, work); err != nil {
		t.Fatal(err)
	}
	next := dispatchTest(t, s, j, manageInput{ID: c.ID, Text: "login only", Supersedes: first.ID})
	if _, err := s.complete(ctx, j, state); err != nil {
		t.Fatal(err)
	}
	work.Final = "old answer"
	if _, err := s.complete(ctx, target, work); err != nil {
		t.Fatal(err)
	}
	old := callbackTest(t, s, first.ID)
	if !old.Read || old.Review != "expired" {
		t.Fatalf("late result %+v", old)
	}
	if err := s.promoteQueues(ctx); err != nil {
		t.Fatal(err)
	}
	finishReportTarget(t, s, c.ID, "login only")
	ev := callbackTest(t, s, next.ID)
	parent, state := receiveReports(t, s, j)
	review := &tool.TaskReview{ReportID: ev.ReportID, Verdict: "passed", Checks: []tool.TaskCheck{{Criterion: "login", Outcome: "passed", Evidence: "checked"}}}
	if _, err := s.reviewReport(ctx, parent, "current", review); err != nil {
		t.Fatal(err)
	}
	if err := s.DB.Write(ctx, func(tx *ent.Tx) error { return recoverReviews(ctx, tx, parent, "interrupted") }); err != nil {
		t.Fatal(err)
	}
	notice := s.DB.ResidentEvent.Query().Where(residentevent.KindEQ("delegation_review")).OnlyX(ctx)
	if !strings.Contains(notice.Body, ev.ReportID) || !strings.Contains(notice.Body, "passed") {
		t.Fatalf("unsent verdict recovery %s", notice.Body)
	}
	submitTest(t, s, j.conversation, "further correction", "steer")
	if _, err := s.Clara.SendOutput(ctx, "one", j.conversation, parent.turn, "send", SendOutput{Text: "old answer", Channel: "web", ReportIDs: []string{ev.ReportID}}); !errors.Is(err, errPendingInstructions) {
		t.Fatalf("old send: %v", err)
	}
	if _, err := s.receive(ctx, parent, state); err != nil {
		t.Fatal(err)
	}
	pending, err := s.pendingReviews(ctx, j.conversation)
	if err != nil || len(pending) != 1 || pending[0].ReportID != ev.ReportID || pending[0].Review != "pending" {
		t.Fatalf("stale review not reopened: %+v %v", pending, err)
	}
	details, err := s.readReport(ctx, parent, ev.ReportID)
	if err != nil || details.Review != "pending" || len(details.Checks) != 0 {
		t.Fatalf("stale checks exposed: %+v %v", details, err)
	}
	if _, err := s.reviewReport(ctx, parent, "current", review); !errors.Is(err, errStaleReport) {
		t.Fatalf("replayed stale verdict: %v", err)
	}
	if _, err := s.reviewReport(ctx, parent, "fresh", review); err != nil {
		t.Fatal(err)
	}
}

func TestDelegationEvidenceAfterDispatch(t *testing.T) {
	s := testService(t)
	ctx := t.Context()
	j, _ := supervisorTest(t, s)
	c := ordinaryTest(t, s)
	first := dispatchTest(t, s, j, manageInput{ID: c.ID, Text: "first", Acceptance: []string{"first"}})
	target := nextJob(t, s, c.ID)
	state, err := s.begin(ctx, target)
	if err != nil {
		t.Fatal(err)
	}
	appendCheck := func(id string) {
		t.Helper()
		if _, err := s.receive(ctx, target, state); err != nil {
			t.Fatal(err)
		}
		state.History = append(state.History,
			model.Message{Role: model.MessageRoleAssistant, Content: []model.MessagePart{model.ToolCallPart{ToolCallID: id, ToolName: "read"}}},
			model.Message{Role: model.MessageRoleTool, Content: []model.MessagePart{model.ToolResultPart{ToolCallID: id, Output: model.ToolResultOutputContentText{Text: "ok"}}}},
		)
	}
	appendCheck("early")
	second := dispatchTest(t, s, j, manageInput{ID: c.ID, Text: "second", Acceptance: []string{"second"}, Mode: "steer"})
	appendCheck("late")
	if _, err := s.complete(ctx, target, state); err != nil {
		t.Fatal(err)
	}
	one, two := callbackTest(t, s, first.ID), callbackTest(t, s, second.ID)
	if len(one.Observations) != 2 || len(two.Observations) != 1 || two.Observations[0].CallID != "late" {
		t.Fatalf("receipt windows %+v %+v", one.Observations, two.Observations)
	}
}

func TestDelegationContinueRequiresCorrection(t *testing.T) {
	s := testService(t)
	ctx := t.Context()
	parent, _ := supervisorTest(t, s)
	c := ordinaryTest(t, s)
	first := dispatchTest(t, s, parent, manageInput{ID: c.ID, Text: "original"})
	target := nextJob(t, s, c.ID)
	state := startedContinueFixture(t, s, target)
	state.ModelReplayable = new(true)
	dispatchTest(t, s, parent, manageInput{ID: c.ID, Text: "correction", Supersedes: first.ID})
	finishContinueFixture(t, s, target, state)
	if err := s.DB.Read(ctx, func(tx *ent.Tx) error {
		current, err := tx.Run.Get(ctx, target.turn)
		if err != nil {
			return err
		}
		_, compatible, err := continueDelegations(ctx, tx, current)
		if compatible {
			t.Error("continued superseded work without its correction")
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
}

func TestDelegationContinueLatestReadRevision(t *testing.T) {
	s := testService(t)
	ctx := t.Context()
	parent, _ := supervisorTest(t, s)
	c := ordinaryTest(t, s)
	d := dispatchTest(t, s, parent, manageInput{ID: c.ID, Text: "original"})
	target := nextJob(t, s, c.ID)
	state := startedContinueFixture(t, s, target)
	state.ModelReplayable = new(true)
	for _, text := range []string{"revision", "final"} {
		d = dispatchTest(t, s, parent, manageInput{ID: c.ID, Text: text, Mode: "steer", Supersedes: d.ID})
		if _, err := s.receive(ctx, target, state); err != nil {
			t.Fatal(err)
		}
	}
	finishContinueFixture(t, s, target, state)
	if err := s.DB.Read(ctx, func(tx *ent.Tx) error {
		current, err := tx.Run.Get(ctx, target.turn)
		if err != nil {
			return err
		}
		ids, compatible, err := continueDelegations(ctx, tx, current)
		if !compatible || len(ids) != 1 || ids[0] != d.ID {
			t.Errorf("reopened %v compatible %v", ids, compatible)
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
}
