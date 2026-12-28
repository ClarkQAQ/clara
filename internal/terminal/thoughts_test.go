package terminal

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
	"time"

	session "clara/internal/store/code"
	"clara/pkg/core"
	"clara/pkg/model"
)

func TestVisibleThoughtStreamAndTranscript(t *testing.T) {
	a := testApp(t)
	a.run = &core.Run{ID: "run"}
	a.view.color = true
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
	screen := strings.Join(a.pane().rows, "\n")
	if !strings.Contains(screen, dim+"\x1b[3mvisible paragraph") || strings.Contains(screen, "private payload") || len(a.view.history) != 0 {
		t.Fatalf("live paragraph: %q", screen)
	}
	emit("reasoning_delta", "overlap", "Updated summary")
	screen = stripStyles(strings.Join(a.pane().rows, "\n"))
	if strings.Count(screen, "Updated summary") != 1 || strings.Contains(screen, "visible paragraph") || strings.Contains(screen, "overlap") {
		t.Fatalf("live summary: %q", screen)
	}
	// Some providers batch a text token and the last reasoning chunk.
	emit("text_start", "")
	emit("text_delta", "answer")
	at = at.Add(83 * time.Millisecond)
	emit("reasoning_end", "", "Updated summary")
	emit("reasoning_end", "", "Updated summary")
	emit("text_end", "")
	if len(a.view.history) != 2 || a.view.history[0].Kind != session.ThoughtKind ||
		a.view.history[1].Kind != "assistant" || a.view.history[1].Text != "answer" {
		t.Fatalf("wrong stream ordering: %+v", a.view.history)
	}
	screen = stripStyles(strings.Join(a.view.cellRows(a.view.history[0]), "\n"))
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
			p := painter{color: color, width: width}
			rows := p.cellRows(cell)
			for _, row := range rows {
				if widthOf(stripStyles(row)) > width || strings.Contains(row, "\x1b[2J") || (!color && strings.Contains(row, "\x1b")) {
					t.Fatalf("width %d, color %t: %q", width, color, row)
				}
			}
			if len(rows) != 3 || rows[2] != "" {
				t.Fatalf("expected two preview lines and a separator, got %q", rows)
			}
			if width >= 16 && stripStyles(strings.Join(rows, "\n")) != "  段落一\n  paragraph two…\n" {
				t.Fatalf("preview should skip blank lines: %q", rows)
			}
			p.outputsExpanded = true
			rows = p.cellRows(cell)
			if width >= 16 && !strings.Contains(stripStyles(strings.Join(rows, "\n")), "段落一\n\n  paragraph two") {
				t.Fatalf("paragraphs changed: %q", rows)
			}
		}
	}
}

func TestThoughtPreviewCountsWrappedRows(t *testing.T) {
	p := painter{width: 8}
	for _, tc := range []struct{ text, want string }{
		{"**short**", "  short\n"},
		{"abcdefghi", "  abcdef\n  ghi\n"},
		{"一二三四五六", "  一二三\n  四五六\n"},
		{"一二三四五六七", "  一二三\n  四五…\n"},
		{"first\n\n**two**\nthird", "  first\n  two…\n"},
		{"abcdefghi\nthird", "  abcdef\n  ghi…\n"},
	} {
		cell := session.Cell{Kind: session.ThoughtKind, Text: tc.text}
		if got := strings.Join(p.thoughtRows(cell), "\n"); got != tc.want {
			t.Errorf("%q: got %q, want %q", tc.text, got, tc.want)
		}
	}
}

func TestThoughtToggleWithoutTools(t *testing.T) {
	a := testApp(t)
	a.configureUI()
	var out bytes.Buffer
	a.view.output, a.view.width = &out, 46
	start := time.Unix(100, 0)
	a.thoughts.Observe(core.Event{Kind: "reasoning_start", At: start}, model.StreamPart{})
	a.thoughts.Observe(core.Event{Kind: "reasoning_delta"}, model.StreamPart{Delta: "First **line**\nSecond line\n\nFurther detail."})
	draw := func(expanded bool) {
		t.Helper()
		out.Reset()
		if err := a.draw(); err != nil {
			t.Fatal(err)
		}
		screen := stripStyles(out.String())
		if !strings.Contains(screen, "Second line") || strings.Contains(screen, "Further detail.") != expanded ||
			strings.Contains(screen, "Second line…") == expanded || strings.Contains(screen, "83ms") {
			t.Fatalf("expanded=%t, got %q", expanded, screen)
		}
	}
	draw(false)
	a.handle(key{code: "ctrl-o"})
	draw(true)
	a.finishThoughts(start.Add(83 * time.Millisecond))
	draw(true)
	a.handle(key{code: "ctrl-o"})
	draw(false)
	a.handle(key{code: "ctrl-o"})
	draw(true)
	if folded := strings.Join(a.view.sectionSummary(a.view.history), ""); strings.Contains(folded, "83ms") {
		t.Fatalf("unexpected thought duration in %q", folded)
	}
}
