package terminal

import (
	"bytes"
	"fmt"
	"strings"
	"testing"

	session "clara/internal/selected/coding/code/store"
	"clara/pkg/tui"
)

func TestPaintHistoryReflowsAllRows(t *testing.T) {
	p := painter{Screen: tui.Screen{Width: 24}}
	p.remember("user", "oldest prompt")
	p.remember("assistant", "start of long reply\n"+strings.Repeat("abcdefgh ", 4000)+"\nend of long reply")
	p.remember("user", "latest prompt")
	if p.Buffer.Len() != 0 {
		t.Fatal("remembering cells wrote terminal output")
	}
	p.paintHistory()
	if strings.Count(p.Buffer.String(), "\r\n") <= 1000 {
		t.Fatal("short replay")
	}
	for _, width := range []int{24, 80, 22} {
		p.Width = width
		p.rebuild()
		out := p.Buffer.String()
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
	p := painter{Screen: tui.Screen{Width: 80, Output: &output}, outputsExpanded: true}
	var body strings.Builder
	for i := range 5000 {
		fmt.Fprintf(&body, "工具输出-%05d\n", i)
	}
	p.rememberCell(session.Cell{Tool: &session.ToolActivity{CallID: "read", Name: "read", Status: "succeeded", Output: body.String()}})
	p.paintHistory()
	if output.Len() == 0 || p.Buffer.Len() >= 64<<10 {
		t.Fatalf("unbatched output %d %d", output.Len(), p.Buffer.Len())
	}
	if err := p.frame(tui.Layout{}); err != nil {
		t.Fatal(err)
	}
	if got := strings.Count(output.String(), "工具输出-"); got != 5000 {
		t.Fatalf("replayed %d lines", got)
	}
}
