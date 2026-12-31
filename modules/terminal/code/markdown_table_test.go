package terminal

import (
	"bytes"
	"strings"
	"testing"

	"clara/pkg/tui"
)

const caseTable = "名称 | 角色 | 费用\n:--- | :---: | ---:\n" +
	"**林晓峰** | A\\|B | 120\n" +
	"安行保险浙江分公司 | `机构` | 36,800"

func TestMarkdownTableNarrowAndResize(t *testing.T) {
	p := painter{Screen: tui.Screen{Width: 31, Color: true}}
	p.remember("assistant", caseTable)
	narrow := tui.StripStyles(strings.Join(p.cellRows(p.history[0]), "\n"))
	for _, field := range []string{"名称: 林晓峰", "角色: A|B", "名称: 安行保险浙江分公司", "费用: 36,800"} {
		if !strings.Contains(narrow, field) {
			t.Fatalf("missing %q from narrow layout %q", field, narrow)
		}
	}
	p.Width++
	wide := tui.StripStyles(strings.Join(p.cellRows(p.history[0]), "\n"))
	if !strings.Contains(wide, "┼") || strings.Contains(wide, "名称:") {
		t.Fatalf("expected aligned columns after resize: %q", wide)
	}
	disabled := false
	p.markdown = &disabled
	if plain := tui.StripStyles(strings.Join(p.cellRows(p.history[0]), "\n")); !strings.Contains(plain, ":--- | :---: | ---:") || !strings.Contains(plain, "**林晓峰**") {
		t.Fatalf("plain text changed: %q", plain)
	}
}

func TestMarkdownTableStreamingKeepsEarlierRows(t *testing.T) {
	a := testApp(t)
	a.view.Width = 48
	a.stream = caseTable + strings.Repeat("\nA | B | C", 20)
	before := a.streamDisplayRows()
	a.stream += "\n" + strings.Repeat("超长名称", 20) + " | 机构 | 100"
	after := a.streamDisplayRows()
	if len(after) <= len(before) || strings.Join(before[:len(before)-1], "\n") != strings.Join(after[:len(before)-1], "\n") {
		t.Fatal("adding a long row changed earlier columns")
	}
	a.flushStream()
	if len(a.view.history) != 1 || strings.Join(a.view.cellRows(a.view.history[0]), "\n") != strings.Join(after, "\n") {
		t.Fatal("history differs from streaming table")
	}
}

func TestMarkdownTableStreamingFillsWrappedRow(t *testing.T) {
	a := testApp(t)
	var screen bytes.Buffer
	a.view.Width, a.view.Output = 48, &screen
	a.stream = "| Name | Cost |\n| --- | ---: |\n| " + strings.Repeat("长名称", 36)
	if err := a.draw(); err != nil {
		t.Fatal(err)
	}
	screen.Reset()
	a.stream += " | 36,800 |"
	if err := a.draw(); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(screen.String(), "36,800") {
		t.Fatal("later column missing from the streamed row")
	}
	screen.Reset()
	a.stream += "\n| A | 120 |"
	if err := a.draw(); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(screen.String(), "36,800") || !strings.Contains(screen.String(), "120") {
		t.Fatal("appending a row should only paint the new tail")
	}
}
