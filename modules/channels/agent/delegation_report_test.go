package messaging_test

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	ent "clara/ent/cloud"
	"clara/ent/cloud/message"
	"clara/ent/cloud/residentevent"
	sessiontools "clara/internal/selected/agent/agent/session"
	"clara/internal/selected/agent/cloud"
	"clara/internal/selected/agent/cloud/agenttest"
	"clara/internal/selected/agent/cloud/inspection"
	"clara/internal/selected/channels/agent"
	chats "clara/internal/selected/chat/cloud"
	"clara/internal/selected/chat/cloud/checkpoint"
	chatlog "clara/internal/selected/chat/cloud/history"
	"clara/internal/selected/chat/cloud/host"
	"clara/internal/selected/chat/cloud/projects"
	turnstate "clara/internal/selected/chat/cloud/turn"
	"clara/pkg/core"
	"clara/pkg/model"
	"clara/pkg/tool/files"
	"clara/pkg/tool/subagent"
)

func receiveReports(t *testing.T, s *agent.Service, j turnstate.Job) (turnstate.Job, *checkpoint.State) {
	t.Helper()
	ctx := t.Context()
	if err := s.Conversations.PromoteEvents(ctx); err != nil {
		t.Fatal(err)
	}
	next := agenttest.NextJob(t, s, j.Conversation)
	state, err := s.Execution.Begin(ctx, next)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Execution.Receive(ctx, next, state); err != nil {
		t.Fatal(err)
	}
	return next, state
}

func finishReportTarget(t *testing.T, s *agent.Service, target, answer string) {
	t.Helper()
	ctx := t.Context()
	j := agenttest.NextJob(t, s, target)
	state, err := s.Execution.Begin(ctx, j)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Execution.Receive(ctx, j, state); err != nil {
		t.Fatal(err)
	}
	state.Final = answer
	if _, err := s.Execution.Complete(ctx, j, state); err != nil {
		t.Fatal(err)
	}
}

func TestDelegationReportDeliveryBatch(t *testing.T) {
	s := agenttest.New(t)
	ctx := t.Context()
	j, state := agenttest.SupervisorTest(t, s)
	c := agenttest.OrdinaryTest(t, s)
	first := agenttest.DispatchTest(t, s, j, sessiontools.Request{ID: c.ID, Text: "check login", Acceptance: []string{"login"}})
	second := agenttest.DispatchTest(t, s, j, sessiontools.Request{ID: c.ID, Text: "check registration", Acceptance: []string{"registration"}, Mode: "steer"})
	if _, err := s.Execution.Complete(ctx, j, state); err != nil {
		t.Fatal(err)
	}
	long := strings.Repeat("long report\n", s.Blobs.Limits().OutputBytes/4) + "last failure"
	finishReportTarget(t, s, c.ID, long)
	one, two := agenttest.CallbackTest(t, s, first.ID), agenttest.CallbackTest(t, s, second.ID)
	if one.ReportID == two.ReportID || one.TurnID != two.TurnID || one.Review != "pending" || one.OutputRef == "" {
		t.Fatal("reports lost their distinct identities")
	}
	if err := s.Conversations.Delete(ctx, "one", c.ID, false); err != nil {
		t.Fatal(err)
	}
	got, err := messaging.ReadReportOutput(ctx, s.DB.Client, j.Conversation, one.OutputRef)
	if err != nil || got != long {
		t.Fatalf("snapshot after target deletion %d: %v", len(got), err)
	}
	if _, err := messaging.ReadReportOutput(ctx, s.DB.Client, c.ID, one.OutputRef); err == nil {
		t.Fatal("snapshot escaped the source conversation")
	}
	limits := core.ToolLimits{Store: inspection.Outputs{DB: s.DB, Conversation: j.Conversation}, OutputBytes: s.Blobs.Limits().OutputBytes}
	for offset := 0; offset < len(got); offset += limits.OutputBytes {
		page, err := new(files.Files).Read().Run(core.WithToolLimits(ctx, limits), model.ToolCall{ID: "page", Input: host.PromptJSON(map[string]any{"ref": one.OutputRef, "byte_offset": offset})})
		if err != nil || page.IsError || !strings.HasPrefix(page.Content, got[offset:min(offset+limits.OutputBytes, len(got))]) {
			t.Fatalf("page %d: %v", offset, err)
		}
	}
	parent, state := receiveReports(t, s, j)
	if err := s.Execution.CheckReply(ctx, parent, state); err != nil || !strings.Contains(state.ReviewReminder, one.ReportID) || !strings.Contains(state.ReviewReminder, two.ReportID) {
		t.Fatalf("review reminder %q %v", state.ReviewReminder, err)
	}
	if prompted, err := s.Messages.RemindReviews(ctx, parent, state); err != nil || prompted {
		t.Fatalf("repeated reminder %t %v", prompted, err)
	}
	if !strings.Contains(host.PromptJSON(state.History), "last failure") || strings.Contains(host.PromptJSON(state.History), "long report") {
		t.Fatal("input must surface the conclusion and preserve a separate paged body")
	}
	send := chatlog.SendOutput{Text: "results", Channel: "web", ReportIDs: []string{one.ReportID, two.ReportID}}
	for i, ev := range []chats.DelegationEvent{one, two} {
		report, err := s.Messages.ReadReport(ctx, parent, ev.ReportID)
		if err != nil || !report.Received || len(report.Deliveries) != 0 || report.Review != "pending" {
			t.Fatalf("pending report: %+v, %v", report, err)
		}
		review := &subagent.Review{ReportID: ev.ReportID, Verdict: "passed", Checks: []subagent.Check{{Criterion: ev.Unverified[0], Outcome: "passed", Evidence: "Reviewed the recorded outcome"}}}
		for range 2 {
			if _, err := s.Messages.ReviewReport(ctx, parent, ev.DispatchID, review); err != nil {
				t.Fatal(err)
			}
		}
		if i == 0 {
			if _, err := s.Messages.SendOutput(ctx, "one", j.Conversation, parent.Turn, "early", send); err == nil {
				t.Fatal("partially reviewed batch sent")
			}
			failed, err := s.Messages.ReadReport(ctx, parent, ev.ReportID)
			if err != nil || len(failed.Deliveries) != 0 {
				t.Fatal("failed batch retained a receipt")
			}
		}
	}
	for range 2 {
		if _, err := s.Messages.SendOutput(ctx, "one", j.Conversation, parent.Turn, "batch", send); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.Messages.SendOutput(ctx, "one", j.Conversation, parent.Turn, "duplicate", send); err == nil {
		t.Fatal("duplicate delivered")
	}
	send.Purpose = "attention"
	if _, err := s.Messages.SendOutput(ctx, "one", j.Conversation, parent.Turn, "batch", send); !errors.Is(err, host.ErrInvalid) {
		t.Fatalf("changed send replay: %v", err)
	}
	if _, err := s.Messages.SendOutput(ctx, "one", j.Conversation, parent.Turn, "notice", send); err != nil {
		t.Fatal(err)
	}
	if err := s.DB.Message.UpdateOneID(s.DB.Message.Query().Where(message.KeyEQ(chatlog.OutputMessageKey(parent.Turn, "batch"))).OnlyIDX(ctx)).SetDeliveryState("confirmed").Exec(ctx); err != nil {
		t.Fatal(err)
	}
	for _, ev := range []chats.DelegationEvent{one, two} {
		details, err := s.Messages.ReadReport(ctx, parent, ev.ReportID)
		if err != nil || details.Review != "passed" || len(details.Checks) != 1 || len(details.Deliveries) != 2 || details.Deliveries[0].State != "confirmed" || details.Deliveries[1].State != "delivered" {
			t.Fatalf("delivered: %+v %v", details, err)
		}
	}
	if err := s.DB.Write(ctx, func(tx *ent.Tx) error { return messaging.RecoverReviews(ctx, tx, parent, "failed") }); err != nil {
		t.Fatal(err)
	}
	agenttest.CountTest(t, 0, s.DB.ResidentEvent.Query().Where(residentevent.KindEQ("delegation_review")))
	if _, err := s.Execution.Complete(ctx, parent, state); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Conversations.ControlClara(ctx, "one", j.Conversation, "clear_messages"); err != nil {
		t.Fatal(err)
	}
	if _, err := messaging.ReadReportOutput(ctx, s.DB.Client, j.Conversation, one.OutputRef); err == nil {
		t.Fatal("cleared output recovered")
	}
	agenttest.CountTest(t, 0, s.DB.DelegationReport.Query())
}

func TestDelegationRevisionAndRework(t *testing.T) {
	s := agenttest.New(t)
	ctx := t.Context()
	j, state := agenttest.SupervisorTest(t, s)
	c := agenttest.OrdinaryTest(t, s)
	source := s.DB.Message.Create().SetKey("original").SetConversationID(j.Conversation).SetTurnID(j.Turn).SetRole("user").SetBody("Login and registration").SetCreatedAt(host.Now()).SaveX(ctx)
	in := sessiontools.Request{ID: c.ID, Action: "send", Text: "Do both", Acceptance: []string{"works"}, Sources: []subagent.DecisionSource{{Message: chatlog.MessageReference(source), Kind: "decision"}}}
	first, err := s.SessionTools.DispatchMessage(ctx, j, "delegate", in)
	if err != nil {
		t.Fatal(err)
	}
	in.Acceptance = []string{"another"}
	if _, err := s.SessionTools.DispatchMessage(ctx, j, "delegate", in); !errors.Is(err, host.ErrInvalid) {
		t.Fatalf("changed criteria: %v", err)
	}
	update := s.DB.Message.Create().SetKey("correction").SetConversationID(j.Conversation).SetTurnID(j.Turn).SetRole("user").SetBody("Only login").SetCreatedAt(host.Now()).SaveX(ctx)
	second := agenttest.DispatchTest(t, s, j, sessiontools.Request{ID: c.ID, Text: "Limit scope", Sources: []subagent.DecisionSource{{Message: chatlog.MessageReference(update), Kind: "correction"}}, Supersedes: first.ID})
	third := agenttest.DispatchTest(t, s, j, sessiontools.Request{ID: c.ID, Text: "Verify login only", Supersedes: second.ID})
	if first.TurnID != second.TurnID || first.TurnID != third.TurnID {
		t.Fatalf("correction assignments detached: %+v %+v %+v", first, second, third)
	}
	if _, err := s.Execution.Complete(ctx, j, state); err != nil {
		t.Fatal(err)
	}
	finishReportTarget(t, s, c.ID, "missing check")
	ev := agenttest.CallbackTest(t, s, third.ID)
	for _, prev := range []chats.DispatchReceipt{first, second} {
		if old := agenttest.CallbackTest(t, s, prev.ID); old.Review != "expired" || old.Read {
			t.Fatalf("obsolete: %+v", old)
		}
	}
	if ev.Revision != 3 || !ev.Read {
		t.Fatalf("current: %+v", ev)
	}
	parent, _ := receiveReports(t, s, j)
	details, err := s.Messages.ReadReport(ctx, parent, ev.ReportID)
	if err != nil || len(details.Assignment.Sources) != 2 || details.Assignment.Sources[1].Text != "Only login" || details.Assignment.Sources[0].Message == first.MessageID {
		t.Fatalf("sources: %+v %v", details, err)
	}
	review := &subagent.Review{ReportID: ev.ReportID, Verdict: "needs_work", Checks: []subagent.Check{{Criterion: "works", Outcome: "unverified", Evidence: "No test result"}}}
	if _, err := s.Messages.ReviewReport(ctx, parent, "check", review); err != nil {
		t.Fatal(err)
	}
	rework := sessiontools.Request{Action: "send", ID: c.ID, Text: "Run the missing test", Supersedes: ev.DispatchID, Rework: ev.ReportID}
	fix, err := s.SessionTools.DispatchMessage(ctx, parent, "repair", rework)
	if err != nil {
		t.Fatal(err)
	}
	if replay, err := s.SessionTools.DispatchMessage(ctx, parent, "repair", rework); err != nil || replay.ID != fix.ID {
		t.Fatalf("rework replay %+v %v", replay, err)
	}
	if _, err := s.SessionTools.DispatchMessage(ctx, parent, "again", rework); !errors.Is(err, chats.ErrStaleReport) {
		t.Fatalf("repeated rework: %v", err)
	}
	current, err := s.Messages.PendingReviews(ctx, parent.Conversation)
	if err != nil || len(current) != 0 {
		t.Fatalf("stale reviews recovered %+v %v", current, err)
	}
}

func TestDelegationReviewInterruptionAndNewInput(t *testing.T) {
	s := agenttest.New(t)
	ctx := t.Context()
	j, state := agenttest.SupervisorTest(t, s)
	c := agenttest.OrdinaryTest(t, s)
	first := agenttest.DispatchTest(t, s, j, sessiontools.Request{ID: c.ID, Text: "check login", Acceptance: []string{"login"}})
	if _, err := s.Execution.Complete(ctx, j, state); err != nil {
		t.Fatal(err)
	}
	finishReportTarget(t, s, c.ID, "login done")
	ev := agenttest.CallbackTest(t, s, first.ID)
	parent, _ := receiveReports(t, s, j)
	for range 2 {
		if err := s.DB.Write(ctx, func(tx *ent.Tx) error { return messaging.RecoverReviews(ctx, tx, parent, "interrupted") }); err != nil {
			t.Fatal(err)
		}
	}
	agenttest.CountTest(t, 1, s.DB.ResidentEvent.Query().Where(residentevent.KindEQ("delegation_review")))
	agenttest.SubmitTest(t, s, j.Conversation, "change login", "steer")
	review := &subagent.Review{ReportID: ev.ReportID, Verdict: "passed", Checks: []subagent.Check{{Criterion: "login", Outcome: "passed", Evidence: "Login works"}}}
	if _, err := s.Messages.ReviewReport(ctx, parent, "check", review); !errors.Is(err, chats.ErrPendingInstructions) {
		t.Fatalf("new input did not block old verdict: %v", err)
	}
	if err := s.DB.Write(ctx, func(tx *ent.Tx) error { return messaging.RecoverReviews(ctx, tx, parent, "stopped") }); err != nil {
		t.Fatal(err)
	}
	rows, err := s.Messages.PendingReviews(ctx, j.Conversation)
	if err != nil || len(rows) > 0 {
		t.Fatalf("cancelled review: %+v %v", rows, err)
	}
}

func TestDelegationReportProjectMoveAndMissingFile(t *testing.T) {
	s := agenttest.New(t)
	ctx := t.Context()
	j, state := agenttest.SupervisorTest(t, s)
	c := agenttest.OrdinaryTest(t, s)
	d := agenttest.DispatchTest(t, s, j, sessiontools.Request{ID: c.ID, Text: "generate output", Acceptance: []string{"report"}})
	if _, err := s.Execution.Complete(ctx, j, state); err != nil {
		t.Fatal(err)
	}
	target := agenttest.NextJob(t, s, c.ID)
	work, err := s.Execution.Begin(ctx, target)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Execution.Receive(ctx, target, work); err != nil {
		t.Fatal(err)
	}
	if err := s.DB.Message.Create().SetKey("file").SetConversationID(c.ID).SetTurnID(target.Turn).SetRole("assistant").SetBody("").SetAttachment(json.RawMessage(`{"path":"/missing.txt","name":"missing.txt"}`)).SetCreatedAt(host.Now()).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	work.Final = "document prepared"
	if _, err := s.Execution.Complete(ctx, target, work); err != nil {
		t.Fatal(err)
	}
	ev := agenttest.CallbackTest(t, s, d.ID)
	parent, _ := receiveReports(t, s, j)
	info, err := s.Messages.ReadReport(ctx, parent, ev.ReportID)
	if err != nil || len(info.Unavailable) != 1 || info.Unavailable[0] != "/missing.txt" {
		t.Fatalf("missing attachment %+v %v", info, err)
	}
	project := agenttest.TestProject(t, s, "moved")
	if _, err := s.Projects.MoveConversation(ctx, "one", c.ID, project.ID, nil, projects.SidebarOrder{}); err != nil {
		t.Fatal(err)
	}
	info, err = s.Messages.ReadReport(ctx, parent, ev.ReportID)
	if err != nil || info.Review != "expired" {
		t.Fatalf("moved %+v %v", info, err)
	}
	review := &subagent.Review{ReportID: ev.ReportID, Verdict: "passed", Checks: []subagent.Check{{Criterion: "report", Outcome: "passed", Evidence: "read"}}}
	if _, err := s.Messages.ReviewReport(ctx, parent, "moved", review); !errors.Is(err, chats.ErrStaleReport) {
		t.Fatalf("moved verdict: %v", err)
	}
}

func TestDelegationReportLateSupersession(t *testing.T) {
	s := agenttest.New(t)
	ctx := t.Context()
	j, state := agenttest.SupervisorTest(t, s)
	c := agenttest.OrdinaryTest(t, s)
	first := agenttest.DispatchTest(t, s, j, sessiontools.Request{ID: c.ID, Text: "check both", Acceptance: []string{"login"}})
	target := agenttest.NextJob(t, s, c.ID)
	work, err := s.Execution.Begin(ctx, target)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Execution.Receive(ctx, target, work); err != nil {
		t.Fatal(err)
	}
	next := agenttest.DispatchTest(t, s, j, sessiontools.Request{ID: c.ID, Text: "login only", Supersedes: first.ID})
	if _, err := s.Execution.Complete(ctx, j, state); err != nil {
		t.Fatal(err)
	}
	work.Final = "old answer"
	if _, err := s.Execution.Complete(ctx, target, work); err != nil {
		t.Fatal(err)
	}
	old := agenttest.CallbackTest(t, s, first.ID)
	if !old.Read || old.Review != "expired" {
		t.Fatalf("late result %+v", old)
	}
	if err := s.Conversations.PromoteQueues(ctx); err != nil {
		t.Fatal(err)
	}
	finishReportTarget(t, s, c.ID, "login only")
	ev := agenttest.CallbackTest(t, s, next.ID)
	parent, state := receiveReports(t, s, j)
	review := &subagent.Review{ReportID: ev.ReportID, Verdict: "passed", Checks: []subagent.Check{{Criterion: "login", Outcome: "passed", Evidence: "checked"}}}
	if _, err := s.Messages.ReviewReport(ctx, parent, "current", review); err != nil {
		t.Fatal(err)
	}
	if err := s.DB.Write(ctx, func(tx *ent.Tx) error { return messaging.RecoverReviews(ctx, tx, parent, "interrupted") }); err != nil {
		t.Fatal(err)
	}
	notice := s.DB.ResidentEvent.Query().Where(residentevent.KindEQ("delegation_review")).OnlyX(ctx)
	if !strings.Contains(notice.Body, ev.ReportID) || !strings.Contains(notice.Body, "passed") {
		t.Fatalf("unsent verdict recovery %s", notice.Body)
	}
	agenttest.SubmitTest(t, s, j.Conversation, "further correction", "steer")
	if _, err := s.Messages.SendOutput(ctx, "one", j.Conversation, parent.Turn, "send", chatlog.SendOutput{Text: "old answer", Channel: "web", ReportIDs: []string{ev.ReportID}}); !errors.Is(err, chats.ErrPendingInstructions) {
		t.Fatalf("old send: %v", err)
	}
	if _, err := s.Execution.Receive(ctx, parent, state); err != nil {
		t.Fatal(err)
	}
	pending, err := s.Messages.PendingReviews(ctx, j.Conversation)
	if err != nil || len(pending) != 1 || pending[0].ReportID != ev.ReportID || pending[0].Review != "pending" {
		t.Fatalf("stale review not reopened: %+v %v", pending, err)
	}
	details, err := s.Messages.ReadReport(ctx, parent, ev.ReportID)
	if err != nil || details.Review != "pending" || len(details.Checks) != 0 {
		t.Fatalf("stale checks exposed: %+v %v", details, err)
	}
	if _, err := s.Messages.ReviewReport(ctx, parent, "current", review); !errors.Is(err, chats.ErrStaleReport) {
		t.Fatalf("replayed stale verdict: %v", err)
	}
	if _, err := s.Messages.ReviewReport(ctx, parent, "fresh", review); err != nil {
		t.Fatal(err)
	}
}

func TestDelegationEvidenceAfterDispatch(t *testing.T) {
	s := agenttest.New(t)
	ctx := t.Context()
	j, _ := agenttest.SupervisorTest(t, s)
	c := agenttest.OrdinaryTest(t, s)
	first := agenttest.DispatchTest(t, s, j, sessiontools.Request{ID: c.ID, Text: "first", Acceptance: []string{"first"}})
	target := agenttest.NextJob(t, s, c.ID)
	state, err := s.Execution.Begin(ctx, target)
	if err != nil {
		t.Fatal(err)
	}
	appendCheck := func(id string) {
		t.Helper()
		if _, err := s.Execution.Receive(ctx, target, state); err != nil {
			t.Fatal(err)
		}
		state.History = append(state.History,
			model.Message{Role: model.MessageRoleAssistant, Content: []model.MessagePart{model.ToolCallPart{ToolCallID: id, ToolName: "read"}}},
			model.Message{Role: model.MessageRoleTool, Content: []model.MessagePart{model.ToolResultPart{ToolCallID: id, Output: model.ToolResultOutputContentText{Text: "ok"}}}},
		)
	}
	appendCheck("early")
	second := agenttest.DispatchTest(t, s, j, sessiontools.Request{ID: c.ID, Text: "second", Acceptance: []string{"second"}, Mode: "steer"})
	appendCheck("late")
	if _, err := s.Execution.Complete(ctx, target, state); err != nil {
		t.Fatal(err)
	}
	one, two := agenttest.CallbackTest(t, s, first.ID), agenttest.CallbackTest(t, s, second.ID)
	if len(one.Observations) != 2 || len(two.Observations) != 1 || two.Observations[0].CallID != "late" {
		t.Fatalf("receipt windows %+v %+v", one.Observations, two.Observations)
	}
}

func TestDelegationContinueRequiresCorrection(t *testing.T) {
	s := agenttest.New(t)
	ctx := t.Context()
	parent, _ := agenttest.SupervisorTest(t, s)
	c := agenttest.OrdinaryTest(t, s)
	first := agenttest.DispatchTest(t, s, parent, sessiontools.Request{ID: c.ID, Text: "original"})
	target := agenttest.NextJob(t, s, c.ID)
	state := agenttest.StartedContinueFixture(t, s, target)
	state.ModelReplayable = new(true)
	agenttest.DispatchTest(t, s, parent, sessiontools.Request{ID: c.ID, Text: "correction", Supersedes: first.ID})
	agenttest.FinishContinueFixture(t, s, target, state)
	if err := s.DB.Read(ctx, func(tx *ent.Tx) error {
		current, err := tx.Run.Get(ctx, target.Turn)
		if err != nil {
			return err
		}
		_, compatible, err := chats.ContinueDelegations(ctx, tx, current)
		if compatible {
			t.Error("continued superseded work without its correction")
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
}

func TestDelegationContinueLatestReadRevision(t *testing.T) {
	s := agenttest.New(t)
	ctx := t.Context()
	parent, _ := agenttest.SupervisorTest(t, s)
	c := agenttest.OrdinaryTest(t, s)
	d := agenttest.DispatchTest(t, s, parent, sessiontools.Request{ID: c.ID, Text: "original"})
	target := agenttest.NextJob(t, s, c.ID)
	state := agenttest.StartedContinueFixture(t, s, target)
	state.ModelReplayable = new(true)
	for _, text := range []string{"revision", "final"} {
		d = agenttest.DispatchTest(t, s, parent, sessiontools.Request{ID: c.ID, Text: text, Mode: "steer", Supersedes: d.ID})
		if _, err := s.Execution.Receive(ctx, target, state); err != nil {
			t.Fatal(err)
		}
	}
	agenttest.FinishContinueFixture(t, s, target, state)
	if err := s.DB.Read(ctx, func(tx *ent.Tx) error {
		current, err := tx.Run.Get(ctx, target.Turn)
		if err != nil {
			return err
		}
		ids, compatible, err := chats.ContinueDelegations(ctx, tx, current)
		if !compatible || len(ids) != 1 || ids[0] != d.ID {
			t.Errorf("reopened %v compatible %v", ids, compatible)
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
}
