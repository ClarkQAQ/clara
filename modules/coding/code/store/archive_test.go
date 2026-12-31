package code

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"

	"clara/pkg/appwire"
	"clara/pkg/core"
	"clara/pkg/model"
	"clara/pkg/tool/question"
	"clara/pkg/util/errs"
)

func saveArchiveState(t *testing.T, s *Store, state *core.State) {
	t.Helper()
	state.Revision++
	if err := s.Save(t.Context(), *state); err != nil {
		t.Fatal(err)
	}
}

func readOriginal(t *testing.T, s *Store, anchor appwire.MessagePosition) appwire.MessagePage {
	t.Helper()
	page, err := s.ReadMessages(t.Context(), appwire.MessageQuery{Anchor: anchor})
	if err != nil || page.Message.Position != anchor {
		t.Fatalf("read %v at %v: %v", page.Message.Position, anchor, err)
	}
	return page
}

func TestArchiveBeyondDisplayAndUnicodePaging(t *testing.T) {
	ctx, home := t.Context(), t.TempDir()
	s := New(home, Meta{Project: "/a"})
	defer s.Close()
	prefix := strings.Repeat("文", (256<<10)/3-2)
	body := prefix + "标记" + strings.Repeat("标", searchPageSize+4) + "🦊用户原文"
	reply := strings.Repeat("答", (1<<20)/3+1) + "尾标记"
	state := core.State{ID: "session_long", ActiveRun: "run_started", Messages: []model.Message{model.NewUserMessage(body)}}
	saveArchiveState(t, s, &state)
	initial, err := s.LatestUserMessage(ctx)
	if err != nil || readOriginal(t, s, initial).Next != nil {
		t.Fatalf("current user message: %+v, %v", initial, err)
	}
	state.Staged = []model.Message{{Role: model.MessageRoleAssistant, Content: []model.MessagePart{
		model.TextPart{Text: reply}, model.ToolCallPart{ToolCallID: "private", ToolName: "private", Input: "{}"},
	}}}
	saveArchiveState(t, s, &state)
	saveArchiveState(t, s, &state)
	state.ActiveRun, state.Staged, state.Messages = "", nil, []model.Message{model.NewUserMessage("handoff")}
	saveArchiveState(t, s, &state)
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := Open(home, state.ID, "/a")
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	for _, term := range []string{"文标", "记标", "🦊用户原文"} {
		hits, err := reopened.Search(ctx, appwire.SearchQuery{Query: term})
		if err != nil || len(hits.Matches) != 1 || hits.Matches[0].Role != "user" {
			t.Fatalf("display boundary %q: %+v, %v", term, hits, err)
		}
	}
	query := appwire.SearchQuery{Query: "标标", Occurrences: true}
	count := 0
	for {
		page, err := reopened.Search(ctx, query)
		if err != nil || page.Next != nil || page.IncompleteHistory {
			t.Fatalf("search: %+v, %v", page, err)
		}
		for _, hit := range page.Matches {
			if hit.Sequence != initial.Sequence || hit.Offset != utf8.RuneCountInString(prefix)+2+count {
				t.Fatalf("hit %d: %+v", count, hit)
			}
			count++
		}
		if page.NextOccurrence == nil {
			break
		}
		query.After = page.NextOccurrence
	}
	if count != searchPageSize+3 {
		t.Fatalf("overlapping matches: %d", count)
	}
	page := readOriginal(t, reopened, initial)
	var restored strings.Builder
	for {
		restored.WriteString(page.Message.Text)
		if page.Continue == nil {
			break
		}
		last := page.Message.Position
		page = readOriginal(t, reopened, *page.Continue)
		if page.Earlier == nil || *page.Earlier != last {
			t.Fatalf("missing previous page at %v", page.Message.Position)
		}
	}
	if restored.String() != body || page.Next == nil {
		t.Fatal("lost the full user input or its reply")
	}
	var restoredReply strings.Builder
	for next := page.Next; next != nil; {
		part := readOriginal(t, reopened, *next)
		restoredReply.WriteString(part.Message.Text)
		next = part.Continue
	}
	if restoredReply.String() != reply {
		t.Fatal("assistant reply did not round trip")
	}
	hits, err := reopened.Search(ctx, appwire.SearchQuery{Query: "尾标记", Occurrences: true})
	if err != nil || len(hits.Matches) != 1 || hits.Matches[0].Sequence != page.Next.Sequence {
		t.Fatalf("reply beyond display cap: %+v, %v", hits, err)
	}
	tail := readOriginal(t, reopened, hits.Matches[0].Position())
	if tail.Message.Text != "尾标记" || tail.Next != nil || tail.Previous == nil || *tail.Previous != initial || tail.Message.Coverage != "complete" {
		t.Fatalf("reply tail: %+v", tail)
	}
	if page, err := reopened.Search(ctx, appwire.SearchQuery{Query: "private"}); err != nil || len(page.Matches) != 0 {
		t.Fatalf("exposed tool call: %+v, %v", page, err)
	}
}

func TestArchiveFollowsSharedTurnAndRewind(t *testing.T) {
	ctx, home := t.Context(), t.TempDir()
	parent := New(home, Meta{Project: "/a"})
	defer parent.Close()
	state := core.State{ID: "session_parent"}
	add := func(s *Store, state *core.State, run, text string) {
		state.ActiveRun = run
		state.Messages = append(state.Messages, model.NewUserMessage(text))
		saveArchiveState(t, s, state)
		state.ActiveRun = ""
		saveArchiveState(t, s, state)
	}
	add(parent, &state, "run_z", "Use red")
	first, err := parent.LatestUserMessage(ctx)
	if err != nil {
		t.Fatal(err)
	}
	add(parent, &state, "run_b", "Change to green")
	child, err := parent.Fork(ctx, 1)
	if err != nil {
		t.Fatal(err)
	}
	defer child.Close()
	branch, err := child.Load(ctx, child.Meta().ID)
	if err != nil {
		t.Fatal(err)
	}
	add(child, &branch, "run_a", "Change to blue")
	if err := child.RecordInput(first.TurnID, "Late input"); err != nil {
		t.Fatal(err)
	}
	for _, s := range []*Store{parent, child} {
		p := first
		p.SessionID = s.Meta().ID
		after := readOriginal(t, s, p).Next
		if after == nil {
			t.Fatal("late input missing")
		}
		late := readOriginal(t, s, *after)
		want := "Change to green"
		if s == child {
			want = "Change to blue"
		}
		if late.Message.Text != "Late input" || late.Next == nil || readOriginal(t, s, *late.Next).Message.Text != want {
			t.Fatalf("wrong branch: %+v", late)
		}
	}
	last, err := parent.LatestUserMessage(ctx)
	if err != nil {
		t.Fatal(err)
	}
	last.SessionID = branch.ID
	if _, err := child.ReadMessages(ctx, appwire.MessageQuery{Anchor: last}); !errors.Is(err, errs.ErrNotFound) {
		t.Fatalf("rewound turn remained reachable: %v", err)
	}
	other := New(home, Meta{Project: "/other"})
	if _, err := other.ReadMessages(ctx, appwire.MessageQuery{Anchor: first}); !errors.Is(err, errs.ErrNotFound) {
		t.Fatalf("read outside the selected project: %v", err)
	}
}

func TestArchiveInterruptedAttemptAndRollback(t *testing.T) {
	ctx, home := t.Context(), t.TempDir()
	s := New(home, Meta{Project: "/a"})
	defer s.Close()
	state := core.State{ID: "session_draft", ActiveRun: "run_draft", Messages: []model.Message{model.NewUserMessage("Task")}}
	saveArchiveState(t, s, &state)
	s.ObserveReply(model.StreamPart{Type: model.StreamPartTypeTextDelta, Delta: "discarded"})
	state.Events = []core.Event{
		{Sequence: 1, Kind: "text_delta", Data: json.RawMessage(`{"delta":"discarded"}`)},
		{Sequence: 2, Kind: "text_end"},
		{Sequence: 3, Kind: "input.steering", Data: json.RawMessage(`"Keep steering"`)},
	}
	saveArchiveState(t, s, &state)
	s.ResetReply()
	state.Events = append(state.Events, core.Event{Sequence: 4, Kind: "model.stream_reset"})
	saveArchiveState(t, s, &state)
	s.ObserveReply(model.StreamPart{Type: model.StreamPartTypeTextDelta, Delta: strings.Repeat("词", 100000) + "last fragment"})
	state.ActiveRun = ""
	state.Events = []core.Event{{Sequence: 5000, Kind: "run.cancelled"}}
	db := openFixtureDatabase(t, home)
	if _, err := db.ExecContext(ctx, "CREATE TRIGGER reject_archive BEFORE INSERT ON transcript_messages BEGIN SELECT RAISE(ABORT, 'failed'); END"); err != nil {
		t.Fatal(err)
	}
	state.Revision++
	if err := s.Save(ctx, state); err == nil || s.TurnCount() != 0 {
		t.Fatalf("checkpoint did not roll back: %v", err)
	}
	if _, err := db.ExecContext(ctx, "DROP TRIGGER reject_archive"); err != nil {
		t.Fatal(err)
	}
	if err := s.Save(ctx, state); err != nil {
		t.Fatal(err)
	}
	latest, err := s.LatestUserMessage(ctx)
	if err != nil || readOriginal(t, s, latest).Message.Text != "Keep steering" {
		t.Fatalf("lost steering: %+v, %v", latest, err)
	}
	if page, err := s.Search(ctx, appwire.SearchQuery{Query: "discarded"}); err != nil || len(page.Matches) != 0 {
		t.Fatalf("discarded draft survived reset: %+v, %v", page, err)
	}
	hits, err := s.Search(ctx, appwire.SearchQuery{Query: "last fragment", Occurrences: true})
	if err != nil || len(hits.Matches) != 1 || hits.Matches[0].Coverage != "partial" {
		t.Fatalf("missing final fragment: %+v, %v", hits, err)
	}
}

func TestArchiveApprovalAndAttachmentReferences(t *testing.T) {
	ctx, home := t.Context(), t.TempDir()
	s := New(home, Meta{Project: "/a", PlanMode: new(true)})
	defer s.Close()
	savePlanningReply(t, s, "Intro\n<proposed_plan>\nVerify this unique procedure.\n</proposed_plan>")
	meta := s.Meta()
	if !meta.Pending().Plan {
		t.Fatal("missing pending plan")
	}
	state, err := s.Load(ctx, meta.ID)
	if err != nil {
		t.Fatal(err)
	}
	state.ActiveRun, state.Revision = "run_approval", state.Revision+1
	state.Messages = append(state.Messages, model.NewUserMessage("Implement the approved plan and verify its acceptance criteria.\n\nVerify this unique procedure."))
	if err := s.Save(WithPlanExecution(ctx, PlanExecution{Plan: *meta.PendingPlan, Approval: true}), state); err != nil {
		t.Fatal(err)
	}
	approval, err := s.LatestUserMessage(ctx)
	if err != nil {
		t.Fatal(err)
	}
	page := readOriginal(t, s, approval)
	if page.Message.Kind != "plan_approval" || page.Message.Text != appwire.PlanApprovalPrompt || s.Meta().Pending().Plan {
		t.Fatalf("approval attribution: %+v", page)
	}
	hits, err := s.Search(ctx, appwire.SearchQuery{Query: "unique procedure", Occurrences: true})
	if err != nil || len(hits.Matches) != 1 || hits.Matches[0].Role != "assistant" || readOriginal(t, s, hits.Matches[0].Position()).Message.Kind != ProposedPlanKind {
		t.Fatalf("plan text: %+v, %v", hits, err)
	}
	file, err := SaveAttachment(home, Attachment{Filename: "image.png", MediaType: "image/png"}, []byte("image"))
	if err != nil {
		t.Fatal(err)
	}
	if err := s.RecordFiles(state.ActiveRun, "Picture", []Attachment{file}); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(home, "attachments", file.Hash)); err != nil {
		t.Fatal(err)
	}
	picture, err := s.LatestUserMessage(ctx)
	if err != nil {
		t.Fatal(err)
	}
	files := readOriginal(t, s, picture).Message.Attachments
	if len(files) != 1 || !files[0].Unavailable || files[0].Hash != file.Hash {
		t.Fatalf("unavailable attachment: %+v", files)
	}
}

func TestArchiveTruncatedStartAndMultipartReply(t *testing.T) {
	ctx := t.Context()
	s := New(t.TempDir(), Meta{Project: "/a"})
	defer s.Close()
	state := core.State{ID: "session_batch", ActiveRun: "run_batch",
		Messages: []model.Message{
			{Role: model.MessageRoleAssistant, Content: []model.MessagePart{model.TextPart{Text: "supplied history"}}},
			model.NewUserMessage("first"), model.NewUserMessage("second"),
		},
		Events: []core.Event{{Sequence: 1, RunID: "run_batch", Kind: "run.started", Truncated: true}},
	}
	saveArchiveState(t, s, &state)
	term := strings.Repeat("原文", 111)
	state.Staged = []model.Message{{Role: model.MessageRoleAssistant, Content: []model.MessagePart{
		model.TextPart{Text: "before " + term[:60]}, model.TextPart{Text: term[60:] + " after"},
	}}}
	saveArchiveState(t, s, &state)
	state.Staged, state.ActiveRun = nil, ""
	saveArchiveState(t, s, &state)

	last, err := s.LatestUserMessage(ctx)
	if err != nil {
		t.Fatal(err)
	}
	second := readOriginal(t, s, last)
	if second.Message.Text != "second" || second.Previous == nil || second.Next == nil {
		t.Fatalf("batch input: %+v", second)
	}
	first := readOriginal(t, s, *second.Previous)
	if first.Message.Text != "first" || first.Previous != nil {
		t.Fatalf("unexpected history: %+v", first)
	}
	page, err := s.Search(ctx, appwire.SearchQuery{Query: term})
	want := "before " + term + " after"
	if err != nil || len(page.Matches) != 1 || page.Matches[0].Snippet != want || readOriginal(t, s, *second.Next).Message.Text != want {
		t.Fatalf("multipart reply: %+v, %v", page, err)
	}
}

func TestArchiveOccurrenceCursorAcrossSharedBranch(t *testing.T) {
	ctx := t.Context()
	s := New(t.TempDir(), Meta{Project: "/a"})
	defer s.Close()
	state := core.State{ID: "session_shared", ActiveRun: "run_shared",
		Messages: []model.Message{model.NewUserMessage(strings.Repeat("字", searchPageSize+2))}}
	saveArchiveState(t, s, &state)
	state.ActiveRun = ""
	saveArchiveState(t, s, &state)
	child, err := s.Fork(ctx, -1)
	if err != nil {
		t.Fatal(err)
	}
	defer child.Close()
	counts := map[string]int{}
	query := appwire.SearchQuery{Query: "字字", Scope: "project", Occurrences: true}
	for {
		page, err := s.Search(ctx, query)
		if err != nil {
			t.Fatal(err)
		}
		for _, hit := range page.Matches {
			if counts[hit.SessionID] != hit.Offset {
				t.Fatalf("skipped or duplicated shared message: %+v, %v", hit, counts)
			}
			counts[hit.SessionID]++
		}
		if page.NextOccurrence == nil {
			break
		}
		query.After = page.NextOccurrence
	}
	if len(counts) != 2 || counts[state.ID] != searchPageSize+1 || counts[child.Meta().ID] != searchPageSize+1 {
		t.Fatalf("shared message counts: %v", counts)
	}
}

func TestArchiveLegacyStreamRecovery(t *testing.T) {
	turn := Turn{ID: "run_legacy", Prompt: "Prompt", StreamedCells: []int{1}, StreamedText: "published", Partial: " tail",
		Cells: []Cell{{Kind: "assistant", Text: "earlier"}, {Kind: "assistant", Text: "published"}}}
	var changes turnChanges
	changes.importActive(&turn)
	partial := turn.collect([]core.Event{{Sequence: 1, Kind: "run.cancelled"}})
	changes.addInterrupted(&turn, "", partial)
	if len(changes.messages) != 3 || changes.messages[1].Body != "earlier" || changes.messages[2].Body != "published tail" || changes.messages[2].Coverage != "partial" {
		t.Fatalf("duplicate or lost legacy stream: %+v", changes.messages)
	}
}

func TestArchiveLengthMarksReplyBeforeQuestion(t *testing.T) {
	s := New(t.TempDir(), Meta{Project: "/a"})
	defer s.Close()
	state := core.State{ID: "session_length", ActiveRun: "run_length", Messages: []model.Message{model.NewUserMessage("Ask")}}
	saveArchiveState(t, s, &state)
	call := model.ToolCallPart{ToolName: question.Ask, ToolCallID: "ask", Input: `{"questions":[{"id":"choice","question":"Choose?","options":[{"label":"Yes"}]}]}`}
	state.Staged = []model.Message{{Role: model.MessageRoleAssistant, Content: []model.MessagePart{model.TextPart{Text: "cut reply"}, call}}}
	saveArchiveState(t, s, &state)
	receipt := model.ToolResultPart{ToolCallID: "ask", Output: model.ToolResultOutputContentText{Text: `{"status":"posted","question_id":"posted"}`}}
	state.Messages = append(state.Messages, state.Staged[0], model.Message{Role: model.MessageRoleTool, Content: []model.MessagePart{receipt}})
	state.Staged = nil
	state.Events = []core.Event{{Sequence: 1, Kind: "step.completed", Data: json.RawMessage(`{"finish_reason":"length"}`)}}
	saveArchiveState(t, s, &state)
	for term, coverage := range map[string]string{"cut reply": "partial", "Choose?": "complete"} {
		page, err := s.Search(t.Context(), appwire.SearchQuery{Query: term})
		if err != nil || len(page.Matches) != 1 || page.Matches[0].Coverage != coverage {
			t.Fatalf("wrong coverage for %q: %+v, %v", term, page, err)
		}
	}
}

func TestArchiveSeparatesContinuationImagesFromUserInput(t *testing.T) {
	s := New(t.TempDir(), Meta{Project: "/a"})
	defer s.Close()
	image := func(name string) model.FilePart {
		return model.FilePart{Filename: name, MediaType: "image/png", Data: []byte(name)}
	}
	continuation := model.NewUserMessage("internal continuation", image("goal.png"))
	continuation.Metadata = &model.MessageMetadata{Kind: GoalContinuationKind}
	state := core.State{ID: "session_mixed", ActiveRun: "run_mixed", Messages: []model.Message{
		continuation, model.NewUserMessage("visible", image("user.png")),
	}}
	saveArchiveState(t, s, &state)
	state.ActiveRun = ""
	saveArchiveState(t, s, &state)
	turn, err := s.ReadTurn(0)
	if err != nil || turn.Internal || turn.Prompt != "visible" || len(turn.Attachments) != 1 || turn.Attachments[0].Filename != "user.png" ||
		len(turn.Cells) != 1 || len(turn.Cells[0].Attachments) != 1 || turn.Cells[0].Attachments[0].Filename != "goal.png" {
		t.Fatalf("mixed input replay: %+v, %v", turn, err)
	}
	anchor, err := s.LatestUserMessage(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	page := readOriginal(t, s, anchor)
	files := page.Message.Attachments
	if page.Previous != nil || page.Next != nil || page.Message.Text != "visible" || len(files) != 1 || files[0].Filename != "user.png" {
		t.Fatalf("internal input misattributed: %+v", page)
	}
}
