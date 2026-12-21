package terminal

import (
	"bytes"
	"strings"
	"testing"
)

const caseTable = "名称 | 角色 | 费用\n:--- | :---: | ---:\n" +
	"**林晓峰** | A\\|B | 120\n" +
	"安行保险浙江分公司 | `机构` | 36,800"

func TestMarkdownTableDisplayWidthAndAlignment(t *testing.T) {
	for _, color := range []bool{false, true} {
		p := painter{color: color}
		rows := p.markdownRows(caseTable, 30)
		for i := range rows {
			rows[i] = stripStyles(rows[i])
			if widthOf(rows[i]) > 30 {
				t.Fatalf("overflow: %q", rows[i])
			}
		}
		want := []string{
			"名称     │   角色   │     费用",
			"─────────┼──────────┼─────────",
			"林晓峰   │   A|B    │      120",
			"安行保险 │   机构   │   36,800",
			"浙江分公 │          │ ",
			"司       │          │ ",
		}
		if strings.Join(rows, "\n") != strings.Join(want, "\n") {
			t.Fatalf("table rows %q, want %q", rows, want)
		}
	}
}

func TestMarkdownTableNarrowAndResize(t *testing.T) {
	p := painter{width: 31, color: true}
	p.remember("assistant", caseTable)
	narrow := stripStyles(strings.Join(p.cellRows(p.history[0]), "\n"))
	for _, field := range []string{"名称: 林晓峰", "角色: A|B", "名称: 安行保险浙江分公司", "费用: 36,800"} {
		if !strings.Contains(narrow, field) {
			t.Fatalf("missing %q from narrow layout %q", field, narrow)
		}
	}
	p.width++
	wide := stripStyles(strings.Join(p.cellRows(p.history[0]), "\n"))
	if !strings.Contains(wide, "┼") || strings.Contains(wide, "名称:") {
		t.Fatalf("expected aligned columns after resize: %q", wide)
	}
	disabled := false
	p.markdown = &disabled
	if plain := stripStyles(strings.Join(p.cellRows(p.history[0]), "\n")); !strings.Contains(plain, ":--- | :---: | ---:") || !strings.Contains(plain, "**林晓峰**") {
		t.Fatalf("plain text changed: %q", plain)
	}
}

func TestMarkdownTableBoundaries(t *testing.T) {
	p := painter{}
	table := "| A | B |\n| - | - |\n| x | y |"
	text := "before\n" + table + "\n\nafter\n" + table + "\n| z |\n| too | many | cells |"
	out := strings.Join(p.markdownRows(text, 48), "\n")
	if strings.Count(out, "┼") != 2 || !strings.Contains(out, "\n\nafter\n") || !strings.Contains(out, "z ") || !strings.Contains(out, "| too | many | cells |") {
		t.Fatalf("table boundaries: %q", out)
	}
	out = strings.Join(p.markdownRows(table+"\n## Next | section\n```txt | sample\n"+table+"\n```", 48), "\n")
	if strings.Count(out, "┼") != 1 || !strings.Contains(out, "\nNext | section\n┌ txt | sample") {
		t.Fatalf("heading or code fence treated as a row: %q", out)
	}
	for _, input := range []string{
		"A | B\n--- | not-a-rule\nx | y",
		"A | B\n--- | --- | ---\nx | y",
		"before \\| after\n| --- |",
		"    | A | B |\n    | --- | --- |",
		"\t| A | B |\n\t| --- | --- |",
		"````md\n```\n" + table + "\n````",
		"~~~md\n```\n" + table + "\n~~~",
	} {
		if raw := strings.Join(p.markdownRows(input, 48), "\n"); strings.Contains(raw, "──") || !strings.Contains(raw, "|") {
			t.Fatalf("unexpected table in %q: %q", input, raw)
		}
	}
}

func TestMarkdownTableStreamingKeepsEarlierRows(t *testing.T) {
	a := testApp(t)
	a.view.width = 48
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
	a.view.width, a.view.output = 48, &screen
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

func TestMarkdownHangingIndents(t *testing.T) {
	p := painter{}
	got := p.markdownRows("3. abcdefgh\n  - [x] abcdef\n- [ ] 事项\n> abcdefgh", 8)
	want := "3. abcde\n   fgh\n  ☑ abcd\n    ef\n☐ 事项\n│ abcdef\n│ gh"
	if strings.Join(got, "\n") != want {
		t.Fatalf("hanging indents: %q", got)
	}
}
