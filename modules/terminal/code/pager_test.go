package terminal

import (
	"bytes"
	"fmt"
	"strings"
	"testing"

	session "clara/internal/selected/coding/code/store"
	"clara/pkg/tui"
)

func TestPagerIsReadOnlyAndRestoresMainScreen(t *testing.T) {
	a := testApp(t)
	var out bytes.Buffer
	a.view.Output = &out
	a.host.Config.TUI.PagerLines = new(23)
	a.editor.replace("draft")
	a.editor.at = 2
	a.view.message("user", "oldest")
	a.stream = strings.Repeat("row\n", 1100) + "stream tail"
	draw := func() string {
		t.Helper()
		if err := a.draw(); err != nil {
			t.Fatal(err)
		}
		got := out.String()
		out.Reset()
		for _, sequence := range []string{"\x1b[3J", "\x1b[2J", "\x1b[?1049", "\x1b[?1047", "\x1b[?47"} {
			if strings.Contains(got, sequence) {
				t.Fatalf("unexpected screen control %q", sequence)
			}
		}
		if a.editor.text != "draft" || a.editor.at != 2 {
			t.Fatal("draft changed")
		}
		return got
	}
	draw()
	a.handle(tui.Key{Code: "ctrl-o"})
	if got := draw(); !strings.Contains(got, "\x1b[?25l") || !strings.Contains(got, "stream tail") || strings.Contains(got, "draft") || strings.Contains(got, "oldest") {
		t.Fatalf("opening pager: %q", got)
	}
	r := a.view.pager
	a.stream += " late"
	a.question = &questionForm{}
	for _, k := range []tui.Key{{Code: "text", Text: "ignored"}, {Code: "paste", Text: "/exit"}, {Code: "enter"}, {Code: "ctrl-d"}, {Code: "ctrl-l"}, {Code: "right"}} {
		if a.handle(k) || a.question == nil || a.view.pager != r {
			t.Fatalf("unexpected input handling for %+v", k)
		}
	}
	if got := draw(); got != "" {
		t.Fatalf("frozen page changed: %q", got)
	}
	a.handle(tui.Key{Code: "home"})
	a.handle(tui.Key{Code: "left"})
	var history strings.Builder
	for page := 1; page <= r.index.Pages(); page++ {
		got := draw()
		if !strings.Contains(got, fmt.Sprintf("Page %d/%d", page, r.index.Pages())) || strings.Contains(got, "late") {
			t.Fatalf("page %d: %q", page, got)
		}
		history.WriteString(got)
		a.handle(tui.Key{Code: "page-down"})
	}
	for text, want := range map[string]int{"oldest": 1, "row": 1100, "stream tail": 1} {
		if n := strings.Count(history.String(), text); n != want {
			t.Errorf("%q appears %d times, want %d", text, n, want)
		}
	}
	a.handle(tui.Key{Code: "escape"})
	if a.question == nil || a.view.pager != nil {
		t.Fatal("Esc dismissed the pending question")
	}
	a.question = nil
	if got := draw(); !strings.Contains(got, "\x1b[?25h") || !strings.Contains(got, "draft") || !strings.Contains(got, "stream tail late") {
		t.Fatalf("restoring compact mode: %q", got)
	}
}

func TestPagerRestoresVisibleTranscript(t *testing.T) {
	a := testApp(t)
	screen := newScreen(68, 16)
	a.view.Output, a.view.Width, a.view.Height = screen, screen.width, screen.height
	a.view.message("user", "short conversation")
	a.editor.replace("keep this draft")
	a.editor.at = 4
	draw := func() string {
		t.Helper()
		if err := a.draw(); err != nil {
			t.Fatal(err)
		}
		return strings.Join(screen.lines(), "\n")
	}
	for _, text := range []string{"short reply", strings.Repeat("older lines\n", 40) + "last visible line"} {
		a.view.message("assistant", text)
		before := draw()
		x, y := screen.x, screen.y
		for range 2 {
			a.toggleOutputs()
			if got := draw(); screen.visible || strings.Contains(got, a.editor.text) || !strings.Contains(screen.lines()[screen.height-1], "Page ") {
				t.Fatalf("expected a read-only page:\n%s", got)
			}
			a.handle(tui.Key{Code: "home"})
			draw()
			a.toggleOutputs()
			if got := draw(); got != before || !screen.visible || screen.x != x || screen.y != y {
				t.Fatalf("restored screen or cursor changed:\n%s\nwant:\n%s", got, before)
			}
		}
	}
}

func TestPagerDefersLargeBackgroundWrites(t *testing.T) {
	a := testApp(t)
	var out bytes.Buffer
	a.view.Output = &out
	a.toggleOutputs()
	if err := a.draw(); err != nil || !strings.Contains(out.String(), "Page 1/1") {
		t.Fatalf("empty transcript: %v %q", err, out.String())
	}
	out.Reset()
	line := strings.Repeat("x", 70)
	a.view.message("notice", strings.Repeat(line+"\n", 1200)+"finished")
	if err := a.draw(); err != nil || out.Len() != 0 {
		t.Fatalf("background output leaked: %v %d bytes", err, out.Len())
	}
	a.handle(tui.Key{Code: "ctrl-c"})
	if err := a.draw(); err != nil || !strings.Contains(out.String(), "\x1b[?25h") || strings.Count(out.String(), "finished") != 1 || strings.Count(out.String(), line) != 1200 {
		t.Fatalf("missing or duplicated deferred output: %v", err)
	}
}

func TestPagerRemappingAndResize(t *testing.T) {
	a := testApp(t)
	a.view.Width, a.view.Height = 80, 5
	a.host.Config.TUI.PagerLines = new(4)
	a.host.Config.TUI.Keymap = map[string]map[string]string{"composer": {"toggle_steps": "page-up"}}
	var text strings.Builder
	for i := 1; i <= 14; i++ {
		fmt.Fprintf(&text, "line-%02d\n", i)
	}
	a.view.remember("notice", text.String())
	a.handle(tui.Key{Code: "ctrl-o"})
	if a.view.pager != nil {
		t.Fatal("former shortcut still bound")
	}
	a.handle(tui.Key{Code: "page-up"})
	r := a.view.pager
	if r == nil || !strings.Contains(r.footer(), "Page+Up") {
		t.Fatal("remapped shortcut missing")
	}
	a.handle(tui.Key{Code: "home"})
	a.handle(tui.Key{Code: "right"})
	for _, height := range []int{5, 7, 5} {
		a.view.Height = height
		if err := a.draw(); err != nil {
			t.Fatal(err)
		}
		if rows := r.index.Rows(); !strings.Contains(strings.Join(rows, "\n"), "line-05") || len(rows) != 4 || r.index.Page() != 2 || r.index.Pages() != 4 {
			t.Fatalf("lost reading position on resize: %q", rows)
		}
	}
	a.handle(tui.Key{Code: "end"})
	for _, width := range []int{40, 20, 9, 2, 1, 80} {
		a.view.Width = width
		if err := a.draw(); err != nil || r.index.Page() != r.index.Pages() || tui.Width(tui.StripStyles(r.footer())) > width {
			t.Fatalf("width %d, footer %q: %v", width, r.footer(), err)
		}
	}
	a.handle(tui.Key{Code: "page-up"})
	if a.view.pager != nil {
		t.Fatal("remapped shortcut did not close the pager")
	}
}

func TestPagerUnavailableSavedResult(t *testing.T) {
	a := testApp(t)
	a.host.Config.TUI.PagerLines = new(20)
	a.configureUI()
	ref, err := a.conv.Store.Put(t.Context(), strings.Repeat("saved\n", 100))
	if err != nil {
		t.Fatal(err)
	}
	a.onToolActivity(session.ToolActivity{CallID: "read", Name: "read", Status: "succeeded", OutputRef: ref, Output: "excerpt"})
	a.view.message("assistant", "finished")
	a.toggleOutputs()
	r := a.view.pager
	if r.index.Pages() < 2 {
		t.Fatal("saved result was not expanded")
	}
	r.view.home = t.TempDir()
	a.handle(tui.Key{Code: "home"})
	got := strings.Join(r.index.Rows(), "\n")
	if !strings.Contains(got, "Output may be incomplete") || !strings.Contains(got, "excerpt") || !strings.Contains(got, "finished") || r.index.Pages() != 1 {
		t.Fatalf("unavailable result: %q", got)
	}
}

func TestPagerPageLinesCountWrappedContent(t *testing.T) {
	for _, limit := range []int{1, 3, 4, 5, 11, 12, 13, 1000} {
		t.Run(fmt.Sprint(limit), func(t *testing.T) {
			a := testApp(t)
			a.view.Width, a.view.Height = 12, 5
			a.host.Config.TUI.PagerLines = &limit
			// Ten columns of content per row, plus the transcript marker.
			a.view.remember("notice", strings.Repeat("0123456789", 12))
			a.toggleOutputs()
			r := a.view.pager
			if r.index.Pages() != (12+limit-1)/limit || r.index.Page() != r.index.Pages() {
				t.Fatalf("page %d/%d for %d rows per page", r.index.Page(), r.index.Pages(), limit)
			}
			var total int
			for page := r.index.Pages(); page >= 1; page-- {
				rows := r.index.Rows()
				if len(rows) != min(limit, 12-total) || r.index.Page() != page {
					t.Fatalf("page %d has %d rows", page, len(rows))
				}
				for _, row := range rows {
					if !strings.HasSuffix(row, "0123456789") {
						t.Fatalf("unexpected wrapped row %q", row)
					}
				}
				total += len(rows)
				a.handle(tui.Key{Code: "left"})
			}
			if total != 12 {
				t.Fatalf("got %d content rows", total)
			}
		})
	}
}

func TestPagerStreamsOneNativePageAtATime(t *testing.T) {
	a := testApp(t)
	var out bytes.Buffer
	a.view.Width, a.view.Height, a.view.Output = 100, 15, &out
	a.editor.replace("unsent")
	var body strings.Builder
	for i := range 1001 {
		fmt.Fprintf(&body, "line-%04d %s\n", i, strings.Repeat("x", 70))
	}
	a.onToolActivity(session.ToolActivity{CallID: "cmd", Name: "shell", Status: "succeeded", Output: body.String()})
	draw := func() string {
		t.Helper()
		if err := a.draw(); err != nil {
			t.Fatal(err)
		}
		got := out.String()
		out.Reset()
		return got
	}
	draw()
	a.toggleOutputs()
	last := draw()
	if !strings.Contains(last, "Page 2/2") || strings.Count(last, "line-") != 1000 || strings.Contains(last, "line-0000") || !strings.Contains(last, "line-1000") || strings.Contains(last, "unsent") {
		t.Fatalf("default page has %d lines", strings.Count(last, "line-"))
	}
	if got := draw(); got != "" {
		t.Fatal("idle redraw wrote to native scrollback")
	}
	a.handle(tui.Key{Code: "left"})
	first := draw()
	if !strings.Contains(first, "Page 1/2") || !strings.Contains(first, "line-0000") || strings.Count(first, "line-") != 1 {
		t.Fatalf("first page: %q", first)
	}
	a.handle(tui.Key{Code: "right"})
	if got := draw(); strings.Count(got, "line-") != 1000 || !strings.Contains(got, "line-0001") {
		t.Fatal("returning to the last page lost rows")
	}
	a.handle(tui.Key{Code: "escape"})
	if got := draw(); strings.Count(got, "line-") != 2 || !strings.Contains(got, "unsent") || strings.Contains(got, "Page ") {
		t.Fatalf("compact preview not restored: %d lines", strings.Count(got, "line-"))
	}
}
