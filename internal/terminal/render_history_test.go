package terminal

import (
	"bytes"
	"fmt"
	"strings"
	"testing"

	session "clara/internal/store/code"
)

func TestPaintHistoryReflowsAllRows(t *testing.T) {
	p := painter{width: 24}
	p.remember("user", "oldest prompt")
	p.remember("assistant", "start of long reply\n"+strings.Repeat("abcdefgh ", 4000)+"\nend of long reply")
	p.remember("user", "latest prompt")
	if p.buf.Len() != 0 {
		t.Fatal("remembering cells wrote terminal output")
	}
	p.paintHistory()
	if strings.Count(p.buf.String(), "\r\n") <= 1000 {
		t.Fatal("short replay")
	}
	for _, width := range []int{24, 80, 22} {
		p.width = width
		p.rebuild()
		out := p.buf.String()
		for _, text := range []string{"oldest prompt", "start of long reply", "end of long reply", "latest prompt"} {
			before, after, ok := strings.Cut(out, text)
			if !ok || strings.Contains(before, "Earlier display") {
				t.Fatalf("lost %q", text)
			}
			out = after
		}
	}
}

func TestPaintHistoryStreamsLongOutputs(t *testing.T) {
	var output bytes.Buffer
	p := painter{width: 80, output: &output, outputsExpanded: true}
	var body strings.Builder
	for i := range 5000 {
		fmt.Fprintf(&body, "工具输出-%05d\n", i)
	}
	p.rememberCell(session.Cell{Tool: &session.ToolActivity{CallID: "read", Name: "read", Status: "succeeded", Output: body.String()}})
	p.paintHistory()
	if output.Len() == 0 || p.buf.Len() >= 64<<10 {
		t.Fatalf("unbatched output %d %d", output.Len(), p.buf.Len())
	}
	if err := p.frame(layout{}); err != nil {
		t.Fatal(err)
	}
	if got := strings.Count(output.String(), "工具输出-"); got != 5000 {
		t.Fatalf("replayed %d lines", got)
	}
}

func TestOutputToggleUsesVisibleSuffixAndNativeReplay(t *testing.T) {
	a := testApp(t)
	var out bytes.Buffer
	a.view.output = &out
	a.editor.replace("draft")
	a.editor.at = 2
	a.view.message("user", "oldest")
	a.onToolActivity(session.ToolActivity{CallID: "read", Name: "read", Status: "succeeded", Output: "first\n2\n3\n4\n5\nlast"})
	draw := func() string {
		t.Helper()
		out.Reset()
		if err := a.draw(); err != nil {
			t.Fatal(err)
		}
		if a.editor.text != "draft" || a.editor.at != 2 || strings.Contains(out.String(), "\x1b[?1049") || strings.Contains(out.String(), "\x1b[?1000") {
			t.Fatal("editor or terminal mode changed")
		}
		return out.String()
	}
	draw()
	a.handle(key{code: "ctrl-o"})
	if s := draw(); strings.Contains(s, "\x1b[3J") || strings.Contains(s, "oldest") || !strings.Contains(s, "last") {
		t.Fatalf("local patch %q", s)
	}
	a.view.message("assistant", strings.Repeat("row\n", 1100)+"end")
	draw()
	for _, expand := range []bool{false, true, false} {
		a.handle(key{code: "ctrl-o"})
		s := draw()
		if !strings.Contains(s, "\x1b[3J") || strings.Count(s, "oldest") != 1 || strings.Count(s, "row") != 1100 || strings.Contains(s, "last") != expand {
			t.Fatalf("native replay expanded=%t", expand)
		}
	}
}
