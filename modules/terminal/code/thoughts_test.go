package terminal

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
	"time"

	session "clara/internal/selected/coding/code/store"
	"clara/pkg/core"
	"clara/pkg/model"
	"clara/pkg/tui"
)

func TestVisibleThoughtStreamAndTranscript(t *testing.T) {
	a := testApp(t)
	a.run = &core.Run{ID: "run"}
	a.view.Color = true
	at := time.Now()
	a.activity.start()
	emit := func(kind, delta string, summary ...string) {
		t.Helper()
		body, err := json.Marshal(model.StreamPart{ID: "one", Delta: delta, ProviderMetadata: model.ProviderMetadata{
			ReasoningSummary: summary, EncryptedReasoning: new("private payload"),
		}})
		if err != nil {
			t.Fatal(err)
		}
		a.onRunEvent(runEvent{event: core.Event{At: at, Kind: kind, Data: body}})
	}
	emit("model.started", "")
	emit("reasoning_start", "")
	emit("reasoning_delta", "visible ")
	emit("reasoning_delta", "paragraph")
	screen := strings.Join(a.pane().Rows, "\n")
	if strings.Contains(screen, "Thinking") || strings.Count(screen, "to interrupt)") != 1 || !strings.Contains(screen, tui.Dim+"\x1b[3mvisible paragraph") || strings.Contains(screen, "private payload") || len(a.view.history) != 0 {
		t.Fatalf("live paragraph: %q", screen)
	}
	emit("reasoning_delta", "overlap", "Updated summary")
	screen = tui.StripStyles(strings.Join(a.pane().Rows, "\n"))
	if strings.Count(screen, "Updated summary") != 1 || strings.Contains(screen, "visible paragraph") || strings.Contains(screen, "overlap") {
		t.Fatalf("live summary: %q", screen)
	}
	// Some providers batch a text token and the last reasoning chunk.
	emit("text_start", "")
	emit("text_delta", "answer")
	if strings.Contains(strings.Join(a.pane().Rows, "\n"), "Updated summary") {
		t.Fatal("stream preview stayed visible after answer text started")
	}
	at = at.Add(83 * time.Millisecond)
	emit("reasoning_end", "", "Updated summary")
	emit("reasoning_end", "", "Updated summary")
	emit("text_end", "")
	if len(a.view.history) != 2 || a.view.history[0].Kind != session.ThoughtKind ||
		a.view.history[1].Kind != "assistant" || a.view.history[1].Text != "answer" {
		t.Fatalf("wrong stream ordering: %+v", a.view.history)
	}
	if rows := a.view.cellRows(a.view.history[0]); len(rows) != 0 {
		t.Fatalf("thought remained visible in compact history: %q", rows)
	}
	a.view.outputsExpanded = true
	screen = tui.StripStyles(strings.Join(a.view.cellRows(a.view.history[0]), "\n"))
	if strings.TrimSpace(screen) != "Updated summary" {
		t.Fatalf("committed thought: %q", screen)
	}
	emit("model.stream_reset", "")
	if len(a.view.history) != 0 || len(a.thoughts) != 0 {
		t.Fatal("retry kept the previous attempt")
	}
	emit("reasoning_start", "")
	emit("reasoning_end", "")
	if len(a.view.history) != 0 {
		t.Fatal("encrypted-only reasoning produced a visible step")
	}
}

func TestThoughtRowsRespectTerminalWidthAndColor(t *testing.T) {
	cell := session.Cell{Kind: session.ThoughtKind, Text: "段落一\n\nparagraph two\nlast line\x1b[2J"}
	for _, color := range []bool{true, false} {
		for _, width := range []int{1, 4, 16, 120} {
			p := painter{Screen: tui.Screen{Color: color, Width: width}}
			rows := []string{p.thoughtPreview(cell.Text, time.Unix(10, 0), " (esc to interrupt)")}
			for _, row := range rows {
				if tui.Width(tui.StripStyles(row)) > width || strings.Contains(row, "\x1b[2J") || (!color && strings.Contains(row, "\x1b")) {
					t.Fatalf("width %d, color %t: %q", width, color, row)
				}
			}
			if width >= 16 && !strings.Contains(tui.StripStyles(rows[0]), "last line") {
				t.Fatalf("preview should follow the stream: %q", rows)
			}
			p.outputsExpanded = true
			rows = p.cellRows(cell)
			if width >= 16 && !strings.Contains(tui.StripStyles(strings.Join(rows, "\n")), "段落一\n\n  paragraph two") {
				t.Fatalf("paragraphs changed: %q", rows)
			}
		}
	}
}

func TestThoughtPreviewFollowsLatestLine(t *testing.T) {
	p := painter{Screen: tui.Screen{Width: 8}}
	now := time.Unix(100, 0)
	for _, tc := range []struct{ text, want string }{
		{"**short**", "⠋ short"},
		{"abcdefghi", "⠋ …efghi"},
		{"一二三四五六", "⠋ …五六"},
		{"一二三四五六七", "⠋ …六七"},
		{"first\n\n**two**\nthird\n\n", "⠋ third"},
		{"abcdefghi\nthird", "⠋ third"},
		{"1234567👩‍💻abc", "⠋ …👩‍💻abc"},
	} {
		if got := p.thoughtPreview(tc.text, now, ""); got != tc.want {
			t.Errorf("%q: got %q, want %q", tc.text, got, tc.want)
		}
	}
	if got := p.thoughtPreview("text", now.Add(100*time.Millisecond), ""); got != "⠙ text" {
		t.Fatalf("spinner did not advance: %q", got)
	}
	p.animate = new(false)
	if got := p.thoughtPreview("text", now, ""); got != "• text" {
		t.Fatalf("disabled animations: %q", got)
	}
}

func TestThoughtToggleWithoutTools(t *testing.T) {
	a := testApp(t)
	a.configureUI()
	var out bytes.Buffer
	a.view.Output, a.view.Width = &out, 46
	start := time.Unix(100, 0)
	a.onRunEvent(runEvent{event: core.Event{Kind: "reasoning_start", At: start, Data: []byte(`{}`)}})
	body, _ := json.Marshal(model.StreamPart{Delta: "First **line**\nSecond line\n\nFurther detail."})
	a.onRunEvent(runEvent{event: core.Event{Kind: "reasoning_delta", Data: body}})
	draw := func(live, expanded bool) {
		t.Helper()
		out.Reset()
		if err := a.draw(); err != nil {
			t.Fatal(err)
		}
		screen := tui.StripStyles(out.String())
		if strings.Contains(screen, "Second line") != expanded || strings.Contains(screen, "Further detail.") != (live || expanded) ||
			strings.Contains(screen, "First line") != expanded || strings.Contains(screen, "83ms") {
			t.Fatalf("live=%t, expanded=%t, got %q", live, expanded, screen)
		}
	}
	draw(true, false)
	a.handle(tui.Key{Code: "ctrl-o"})
	draw(true, true)
	a.finishThoughts(start.Add(83 * time.Millisecond))
	out.Reset()
	if err := a.draw(); err != nil || out.Len() != 0 {
		t.Fatalf("thought completion changed the snapshot: %v %q", err, out.String())
	}
	a.handle(tui.Key{Code: "ctrl-o"})
	draw(false, false)
	a.chooseSteps()
	if a.picker != nil {
		t.Fatal("thought-only history appeared in /run steps")
	}
	a.handle(tui.Key{Code: "ctrl-o"})
	draw(false, true)
	if folded := strings.Join(a.view.sectionSummary(a.view.history), ""); strings.Contains(folded, "83ms") {
		t.Fatalf("unexpected thought duration in %q", folded)
	}
}

func TestResumedThoughtOnlyAppearsInExpandedHistory(t *testing.T) {
	a := testApp(t)
	turn := session.Turn{Prompt: "Inspect", Cells: []session.Cell{
		{Kind: session.ThoughtKind, Text: "Saved summary", ThoughtAt: time.Unix(100, 0)},
		{Kind: "assistant", Text: "Done"},
	}}
	for _, cell := range savedTurnCells(turn, true) {
		a.view.rememberCell(cell)
	}
	a.view.rebuild()
	if screen := a.view.Buffer.String(); strings.Contains(screen, "Saved summary") || !strings.Contains(screen, "Done") {
		t.Fatalf("resumed transcript: %q", screen)
	}
	a.toggleOutputs()
	if screen := strings.Join(a.view.pager.index.Rows(), "\n"); strings.Count(screen, "Saved summary") != 1 {
		t.Fatalf("expanded transcript: %q", screen)
	}
	a.toggleOutputs()
	a.toggleSteps(stepKey(turn.Cells[0]))
	a.view.rebuild()
	if screen := a.view.Buffer.String(); strings.Contains(screen, "Thought") || strings.Contains(screen, "Saved summary") {
		t.Fatalf("folded summary leaked into compact history: %q", screen)
	}
}

func TestLiveThoughtStopsAtToolOrRetry(t *testing.T) {
	for _, kind := range []string{"tool.activity", "model.retry", "model.error"} {
		t.Run(kind, func(t *testing.T) {
			a := testApp(t)
			a.run = &core.Run{ID: "run"}
			turn := session.Turn{Prompt: "Inspect"}
			turn.Thoughts.Observe(core.Event{Kind: "reasoning_delta"}, model.StreamPart{Delta: "Still streaming"})
			a.reloadRunDisplay(&turn)
			if !strings.Contains(strings.Join(a.pane().Rows, "\n"), "Still streaming") {
				t.Fatal("missing live preview after stream recovery")
			}
			a.onRunEvent(runEvent{event: core.Event{Kind: kind, Data: []byte(`{}`)}})
			if strings.Contains(strings.Join(a.pane().Rows, "\n"), "Still streaming") {
				t.Fatal("stale reasoning remained in the live pane")
			}
		})
	}
}
