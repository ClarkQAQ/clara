package tui

import (
	"strings"
	"testing"
)

const caseTable = "名称 | 角色 | 费用\n:--- | :---: | ---:\n" +
	"**林晓峰** | A\\|B | 120\n" +
	"安行保险浙江分公司 | `机构` | 36,800"

func TestMarkdownTableDisplayWidthAndAlignment(t *testing.T) {
	for _, color := range []bool{false, true} {
		p := Screen{Color: color}
		rows := p.Markdown(caseTable, 30)
		for i := range rows {
			rows[i] = StripStyles(rows[i])
			if Width(rows[i]) > 30 {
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

func TestMarkdownTableBoundaries(t *testing.T) {
	p := Screen{}
	table := "| A | B |\n| - | - |\n| x | y |"
	text := "before\n" + table + "\n\nafter\n" + table + "\n| z |\n| too | many | cells |"
	out := strings.Join(p.Markdown(text, 48), "\n")
	if strings.Count(out, "┼") != 2 || !strings.Contains(out, "\n\nafter\n") || !strings.Contains(out, "z ") || !strings.Contains(out, "| too | many | cells |") {
		t.Fatalf("table boundaries: %q", out)
	}
	out = strings.Join(p.Markdown(table+"\n## Next | section\n```txt | sample\n"+table+"\n```", 48), "\n")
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
		if raw := strings.Join(p.Markdown(input, 48), "\n"); strings.Contains(raw, "──") || !strings.Contains(raw, "|") {
			t.Fatalf("unexpected table in %q: %q", input, raw)
		}
	}
}

func TestMarkdownHangingIndents(t *testing.T) {
	p := Screen{}
	got := p.Markdown("3. abcdefgh\n  - [x] abcdef\n- [ ] 事项\n> abcdefgh", 8)
	want := "3. abcde\n   fgh\n  ☑ abcd\n    ef\n☐ 事项\n│ abcdef\n│ gh"
	if strings.Join(got, "\n") != want {
		t.Fatalf("hanging indents: %q", got)
	}
}
func TestMarkdownPreservesCodeAndFormatsLinks(t *testing.T) {
	p := Screen{Width: 50, Height: 20, Color: true}
	rows := p.Markdown("## Heading\nA **bold** word and `code`.\n[label](https://example.test)\n```go\nfmt.Println(\"x\")\n```", 48)
	text := StripStyles(strings.Join(rows, "\n"))
	for _, expected := range []string{"Heading", "bold", "code", "label (https://example.test)", "fmt.Println(\"x\")"} {
		if !strings.Contains(text, expected) {
			t.Fatalf("missing %q from %q", expected, text)
		}
	}
	if strings.Contains(text, "**bold**") || strings.Contains(text, "## Heading") {
		t.Fatalf("markdown markers retained: %q", text)
	}
	for _, row := range rows {
		if Width(StripStyles(row)) > 48 {
			t.Fatalf("markdown overflow %q", row)
		}
	}
}
