package terminal

import (
	"strings"
	"testing"
	"time"

	session "clara/internal/selected/coding/code/store"
	"clara/pkg/tui"
)

func TestScriptRowsGroupCodeCallsAndResult(t *testing.T) {
	start := time.Unix(70, 0)
	parent := session.ToolActivity{
		Name: "codemode", Status: "running", Started: start,
		Arguments: `{"code":"const s = await tools.shell({command: 'pwd'})\nreturn s.output"}`,
	}
	children := []session.ToolActivity{
		{Name: "shell", Detail: "pwd", Status: "running", Started: start.Add(time.Second), Output: "live"},
		{Name: "read", Detail: "file.txt", Status: "succeeded", DurationMS: 3, Output: "private to script"},
	}
	p := painter{Screen: tui.Screen{Width: 80, Color: true}}
	render := func() string {
		return tui.StripStyles(strings.Join(p.scriptRows(parent, children, start.Add(1200*time.Millisecond)), "\n"))
	}
	live := render()
	if !strings.HasPrefix(live, p.indicator(start.Add(1200*time.Millisecond))+" Tools(const s = await tools.shell(") ||
		!strings.HasSuffix(live, "\n  return s.output) · 2 calls · 1.2s\n  └ live\n") {
		t.Fatalf("live preview:\n%s", live)
	}
	parent.Status, parent.Output, parent.DurationMS = "succeeded", "done", 1294
	children[0].Status, children[0].Output, children[0].DurationMS = "succeeded", "child log", 285
	const heading = `● Tools(const s = await tools.shell({command: 'pwd'})
  return s.output) · 2 calls · 1.3s
`
	const preview = heading + "  └ done\n"
	if got := render(); got != preview {
		t.Fatalf("script preview:\n%q", got)
	}
	p.outputsExpanded = true
	full := render()
	for _, token := range []string{
		heading,
		"\n    shell pwd · 285ms\n      └ child log",
		"\n    read file.txt · 3ms\n      └ private to script",
		"\n  └ done\n",
	} {
		if !strings.Contains(full, token) {
			t.Fatalf("missing %q in expanded output:\n%s", token, full)
		}
	}
	if strings.ContainsAny(full, "┌│") || !strings.HasSuffix(full, "  └ done\n") {
		t.Fatalf("unexpected script borders: %q", full)
	}
	p.outputsExpanded = false
	if got := render(); got != preview {
		t.Fatalf("did not restore preview:\n%q", got)
	}
}

func TestScriptRowsColorNamesByStatus(t *testing.T) {
	parent := session.ToolActivity{Name: "codemode", Status: "running"}
	children := []session.ToolActivity{
		{Name: "shell", Status: "succeeded", DurationMS: 41},
		{Name: "grep", Status: "failed", DurationMS: 16, Error: "invalid argument"},
		{Name: "read", Status: "running"},
	}
	p := painter{Screen: tui.Screen{Width: 80, Color: true}}
	preview := strings.Join(p.scriptRows(parent, children, time.Time{}), "\n")
	if !strings.Contains(preview, tui.Bold+"Tools") || tui.StripStyles(preview) != p.indicator(time.Time{})+" Tools() · 3 calls\n  └ grep · invalid argument\n" {
		t.Fatalf("expected only the heading and error: %q", preview)
	}
	p.outputsExpanded = true
	raw := strings.Join(p.scriptRows(parent, children, time.Time{}), "\n")
	for _, name := range []string{tui.Bold + "Tools", "\x1b[32mshell", tui.Red + "grep", tui.Accent + "read"} {
		if !strings.Contains(raw, name) {
			t.Fatalf("missing colored name %q in %q", name, raw)
		}
	}
	body := tui.StripStyles(raw)
	if !strings.Contains(body, "grep · failed · 16ms") || strings.Contains(body, "running") || strings.Contains(body, "ok") || strings.Contains(body, " · js") {
		t.Fatalf("unexpected script labels: %q", body)
	}
}

func TestScriptUsesShellMarkerAndTitleStyle(t *testing.T) {
	now := time.Unix(70, 0)
	for _, status := range []string{"running", "succeeded", "failed"} {
		script := session.ToolActivity{Name: "codemode", Arguments: "pwd", Status: status, Output: "result"}
		shell := session.ToolActivity{Name: "shell", Title: "Shell", Detail: "pwd", Status: status, Output: "result"}
		for _, expanded := range []bool{false, true} {
			p := painter{Screen: tui.Screen{Width: 64, Color: true}, outputsExpanded: expanded}
			heading := p.toolRows(script, now)[0]
			marker, _, found := strings.Cut(p.toolRows(shell, now)[0], tui.Bold+"Shell"+tui.Reset)
			if !found || !strings.HasPrefix(heading, marker+tui.Bold+"Tools"+tui.Reset) {
				t.Fatalf("%s, expanded=%t: unexpected marker or title in %q", status, expanded, heading)
			}
		}
	}
}

func TestToolRowsKeepDurationTogether(t *testing.T) {
	for _, name := range []string{"codemode", "shell"} {
		tool := session.ToolActivity{Name: name, Status: "succeeded", Arguments: "echo example", Detail: "echo example", DurationMS: 142, CallCount: 1}
		want := "142ms"
		if name == "codemode" {
			want = "1 call · 142ms"
		}
		for _, expanded := range []bool{false, true} {
			for _, width := range []int{26, 36} {
				p := painter{Screen: tui.Screen{Width: width, Color: true}, outputsExpanded: expanded}
				rows := p.toolRows(tool, time.Time{})
				if got := tui.StripStyles(strings.Join(rows, "\n")); !strings.Contains(got, want) {
					t.Fatalf("%s, expanded=%t: split duration in %q", name, expanded, got)
				}
				for _, row := range rows {
					if tui.Width(tui.StripStyles(row)) > p.Width {
						t.Fatalf("%s overflowed: %q", name, row)
					}
				}
			}
		}
	}
}

func TestToolRowsLimitCommandAndOutputPreviews(t *testing.T) {
	for _, name := range []string{"shell", "bash", "exec_command", "read", "view", "edit", "write", "grep"} {
		tool := session.ToolActivity{
			Name: name, Status: "succeeded", DurationMS: 142,
			Detail: "demo --flag " + strings.Repeat("长路径📁/", 18) + "end",
			Output: "first\nsecond\nthird\nlast",
		}
		for _, color := range []bool{false, true} {
			p := painter{Screen: tui.Screen{Width: 48, Color: color}}
			render := func() string {
				return tui.StripStyles(strings.Join(p.toolRows(tool, time.Time{}), "\n"))
			}
			preview := render()
			if strings.Count(preview, "\n") != 4 || !strings.Contains(preview, "…) · 142ms\n  └ ") ||
				!strings.Contains(preview, "… 2 more lines\n") || strings.Contains(preview, "Ctrl+O") {
				t.Fatalf("%s preview: %q", name, preview)
			}
			tail := name == "shell" || name == "bash" || name == "exec_command"
			if strings.Contains(preview, "first") == tail || strings.Contains(preview, "last") != tail {
				t.Fatalf("%s output order: %q", name, preview)
			}
			p.outputsExpanded = true
			full := render()
			if !strings.Contains(strings.ReplaceAll(full, "\n  ", ""), tool.Detail) || !strings.Contains(full, "first\n    second\n    third\n    last") {
				t.Fatalf("%s expansion: %q", name, full)
			}
			p.outputsExpanded = false
			if got := render(); got != preview {
				t.Fatalf("%s collapse: %q", name, got)
			}
		}
	}
}

func TestToolRowsCompactHeadingFitsTerminal(t *testing.T) {
	exit := 7
	tool := session.ToolActivity{Name: "shell", Title: "Shell", Detail: "echo --color " + strings.Repeat("文件🙂", 12), Status: "failed", ExitCode: &exit, DurationMS: 123}
	for width := 1; width <= 120; width++ {
		p := painter{Screen: tui.Screen{Width: width, Color: true}}
		rows := p.callRows(tool, time.Time{}, width, false)
		if len(rows) > 2 {
			t.Fatalf("too many rows at %d: %q", width, rows)
		}
		for _, row := range rows {
			if tui.Width(tui.StripStyles(row)) > width {
				t.Fatalf("overflow at %d: %q", width, row)
			}
		}
		plain := tui.StripStyles(strings.Join(rows, "\n"))
		if width >= 8 && !strings.Contains(plain, "exit 7") || width >= 16 && !strings.Contains(plain, "exit 7 · 123ms") {
			t.Fatalf("missing status at %d: %q", width, plain)
		}
	}
}

func TestToolRowsReservePreviewSpaceForErrors(t *testing.T) {
	p := painter{Screen: tui.Screen{Width: 44}}
	tool := session.ToolActivity{Name: "shell", Status: "failed", Output: "first\nsecond\nlast", Error: "Command timed out"}
	rows := p.toolOutputRows(tool, p.Width)
	if len(rows) != 2 || !strings.Contains(rows[0], "last") || !strings.Contains(rows[1], tool.Error) {
		t.Fatalf("missing result or failure: %q", rows)
	}
	tool.Error = "failure\nexplanation\nfull details"
	rows = p.toolOutputRows(tool, p.Width)
	if len(rows) != 2 || !strings.Contains(rows[0], "failure") || !strings.Contains(rows[1], "explanation") {
		t.Fatalf("long failure: %q", rows)
	}
	p.outputsExpanded = true
	if rows := p.toolOutputRows(tool, p.Width); len(rows) != 6 || !strings.Contains(rows[5], "full details") {
		t.Fatalf("expanded failure: %q", rows)
	}
}

func TestToolRowsUseWrappedOutputForPreview(t *testing.T) {
	count := 2
	var a app
	a.host.Config.TUI.ToolOutputLines = &count
	a.host.Config.TUI.Keymap = map[string]map[string]string{"composer": {"toggle_steps": "alt-o"}}
	a.configureUI()
	p := &a.view
	p.Width = 44
	tool := session.ToolActivity{Name: "read", Status: "succeeded", DurationMS: 30, Output: strings.Repeat("中文", 30)}
	render := func() string { return tui.StripStyles(strings.Join(p.toolRows(tool, time.Time{}), "\n")) }
	preview := render()
	if strings.Count(preview, "中文") != 20 || !strings.HasSuffix(preview, "… 1 more line\n") || strings.Contains(preview, "Alt+O") {
		t.Fatalf("wrapped preview: %s", preview)
	}
	count = 0
	if got := render(); strings.Contains(got, "中文") || strings.Contains(got, "└") {
		t.Fatalf("output visible with preview disabled: %s", got)
	}
	p.outputsExpanded = true
	if got := render(); strings.Count(got, "中文") != 30 || strings.Contains(got, "Alt+O") {
		t.Fatalf("expanded output: %s", got)
	}
}

func TestToolRowsOmissionMarkersFitNarrowScreens(t *testing.T) {
	for _, tool := range []session.ToolActivity{
		{Name: "shell", Output: "first\nsecond\nthird", OutputBytes: 1024},
		{Name: "read", Output: "first\nsecond\nthird", Omitted: 1},
		{Name: "read", Error: "failure", ErrorRef: "details"},
	} {
		for width := 1; width <= 64; width++ {
			p := painter{Screen: tui.Screen{Width: width}}
			rows := p.toolOutputRows(tool, width)
			preview := strings.Join(rows, "\n")
			if len(rows) > 2 || !strings.Contains(preview, "…") || strings.Contains(preview, "more") || strings.Contains(preview, "Ctrl+O") {
				t.Fatalf("%s, width %d: unexpected preview %q", tool.Name, width, preview)
			}
			for _, row := range rows {
				if tui.Width(row) > width {
					t.Fatalf("%s, width %d: overflowing marker %q", tool.Name, width, row)
				}
			}
		}
	}
}

func TestLiveToolRowsRecoverLongOutputAndRefresh(t *testing.T) {
	a := testApp(t)
	p := painter{Screen: tui.Screen{Width: 72}, home: a.host.Config.Home}
	start := time.Unix(20, 0)
	parent := session.ToolActivity{CallID: "script", Name: "codemode", Status: "running", Started: start}
	data := "first\n" + strings.Repeat("完整行\n", 3000) + "last\n"
	ref, err := a.conv.Store.Put(t.Context(), data)
	if err != nil {
		t.Fatal(err)
	}
	child := session.ToolActivity{
		CallID: "child", ParentToolCallID: parent.CallID, Name: "shell", Status: "succeeded",
		Output: session.CommandPreview(data), OutputRef: ref, OutputKnown: true, OutputBytes: int64(len(data)),
	}
	render := func(at time.Duration) string {
		rows := p.scriptRows(parent, []session.ToolActivity{child}, start.Add(at))
		for _, line := range rows {
			if tui.Width(line) > p.Width {
				t.Fatalf("line exceeds width %d: %q", p.Width, line)
			}
		}
		return strings.Join(rows, "\n")
	}
	if got := render(time.Second); got != p.indicator(start.Add(time.Second))+" Tools() · 1 call · 1.0s\n  └ last\n" {
		t.Fatalf("unexpected live preview: %.400s", got)
	}
	p.outputsExpanded = true
	if got := render(2 * time.Second); !strings.Contains(got, "first") || !strings.Contains(got, "last") || strings.Count(got, "完整行") != 3000 {
		t.Fatalf("missing expanded child data: %.400s", got)
	}
	cache := p.liveTools[child.Key()].output
	if got := render(3 * time.Second); !strings.Contains(got, "3.0s") || &p.liveTools[child.Key()].output[0] != &cache[0] {
		t.Fatalf("spinner tick reloaded unchanged output or clock stalled: %.400s", got)
	}
	p.Width = 10
	render(4 * time.Second)
	child.Output, child.OutputRef, child.OutputBytes = "ok", "", 2
	if got := render(5 * time.Second); !strings.Contains(got, "└ ok") || strings.Contains(got, "完") {
		t.Fatalf("stale live output: %.400s", got)
	}
}

func TestScriptRowsErrorsAndNarrowTerminals(t *testing.T) {
	parent := session.ToolActivity{Name: "codemode", Arguments: "throw new Error('失败')", Status: "failed", Error: "failed once", Output: "failed once"}
	children := []session.ToolActivity{
		{Name: "read", Arguments: `{"path":"🖼.png"}`, Status: "failed", DurationMS: 3, Error: "missing file"},
		{Name: "shell", Detail: "echo 命令", Status: "cancelled", Output: "partial", OutputIncomplete: true},
	}
	for _, color := range []bool{false, true} {
		for _, expanded := range []bool{false, true} {
			p := painter{Screen: tui.Screen{Color: color}, outputsExpanded: expanded}
			for p.Width = 1; p.Width <= 64; p.Width++ {
				rows := p.scriptRows(parent, children, time.Time{})
				for _, line := range rows {
					if tui.Width(tui.StripStyles(line)) > p.Width || !color && strings.Contains(line, "\x1b") {
						t.Fatalf("invalid line at width %d: %q", p.Width, line)
					}
				}
				if !expanded && len(rows) > 5 {
					t.Fatalf("preview too long at width %d: %q", p.Width, rows)
				}
				if p.Width == 64 {
					body := tui.StripStyles(strings.Join(rows, "\n"))
					if strings.Count(body, parent.Error) != 1 || strings.ContainsAny(body, "✓✗○") || strings.Contains(body, "cancelled") {
						t.Fatalf("script errors lost or duplicated:\n%s", body)
					}
					if !strings.Contains(body, "● Tools("+parent.Arguments+") · 2 calls · failed") {
						t.Fatalf("missing script failure: %q", body)
					}
					if !expanded && (strings.Contains(body, "read") || strings.Contains(body, "shell")) {
						t.Fatalf("child calls in preview: %q", body)
					}
					for _, detail := range []string{"read " + children[0].Arguments + " · failed · 3ms", "shell echo 命令", "missing file", "incomplete"} {
						if strings.Contains(body, detail) != expanded {
							t.Fatalf("expanded=%t, unexpected visibility of %q:\n%s", expanded, detail, body)
						}
					}
				}
			}
		}
	}
}

func TestScriptRowsOnlyLabelFailuresWithoutColor(t *testing.T) {
	parent := session.ToolActivity{Name: "codemode", Status: "succeeded"}
	exitCode := 7
	children := []session.ToolActivity{
		{Name: "shell", Status: "failed", ExitCode: &exitCode, Error: "exit 7"},
		{Name: "exec_command", Status: "background"},
	}
	p := painter{Screen: tui.Screen{Width: 64}}
	for _, expanded := range []bool{false, true} {
		p.outputsExpanded = expanded
		body := strings.Join(p.scriptRows(parent, children, time.Time{}), "\n")
		want := "└ shell · exit 7"
		if expanded {
			want = "    shell · failed · exit 7"
		}
		if !strings.Contains(body, want) || strings.Contains(body, "exec_command") != expanded || strings.Contains(body, "background") || strings.Contains(body, "ok") {
			t.Fatalf("unexpected script status: %q", body)
		}
	}
}

func TestToolRowsOrphanKeepsErrorsWithoutPreview(t *testing.T) {
	a := testApp(t)
	count := 0
	p := painter{Screen: tui.Screen{Width: 35}, home: a.host.Config.Home, previewLines: &count}
	tool := session.ToolActivity{ParentToolCallID: "missing", Name: "read", Title: "Read", Detail: "test.txt", Status: "failed", Error: "invalid input"}
	failure := tool.Error + "\n" + strings.Repeat("错误详情\n", 240) + "last detail"
	ref, err := a.conv.Store.Put(t.Context(), failure)
	if err != nil {
		t.Fatal(err)
	}
	tool.ErrorRef = ref
	render := func() string {
		rows := p.stepDetail(tool, time.Now())
		for _, row := range rows {
			if tui.Width(row) > p.Width {
				t.Fatalf("orphan exceeds width: %q", row)
			}
		}
		return strings.Join(rows, "\n")
	}
	if got := render(); !strings.Contains(got, "Read(test.txt)") || !strings.Contains(got, tool.Error+"…") || strings.Contains(got, "Ctrl+O") || strings.Contains(got, "last detail") {
		t.Fatalf("orphan preview: %.300s", got)
	}
	p.outputsExpanded = true
	if got := render(); strings.Count(got, "错误详情") != 240 || !strings.Contains(got, "last detail") {
		t.Fatalf("orphan expansion: %.300s", got)
	}
}

func TestScriptPreviewFitsFourRowsAndPreservesFullDetails(t *testing.T) {
	parent := session.ToolActivity{
		Name: "codemode", Status: "succeeded", DurationMS: 742,
		Arguments: "const data = [\n\n    1,\n" + strings.Repeat("    2,\n", 50) + "];",
		Output:    "first result\nlast result",
	}
	calls := make([]session.ToolActivity, 20)
	for i := range calls {
		calls[i] = session.ToolActivity{Name: "read", Status: "succeeded", DurationMS: 3, Output: "raw output"}
	}
	p := painter{Screen: tui.Screen{Width: 65, Color: true}}
	render := func() string {
		return tui.StripStyles(strings.Join(p.scriptRows(parent, calls, time.Time{}), "\n"))
	}
	preview := render()
	if strings.Count(preview, "\n") > 4 || !strings.HasPrefix(preview, "● Tools(const data = [\n") ||
		!strings.HasSuffix(preview, "1,…) · 20 calls · 742ms\n  └ first result…\n") ||
		strings.Contains(preview, "read") || strings.Contains(preview, "raw output") || strings.Contains(preview, "Ctrl+O") {
		t.Fatalf("preview: %q", preview)
	}
	p.outputsExpanded = true
	if got := render(); strings.Count(got, "2,") != 50 || strings.Count(got, "raw output") != len(calls) || strings.Count(got, "read · 3ms") != len(calls) ||
		!strings.Contains(got, "last result") || strings.Contains(got, "Ctrl+O") {
		t.Fatalf("expanded: %q", got)
	}
	p.outputsExpanded = false
	p.previewLines = new(int)
	if got := render(); strings.Contains(got, "first result") || strings.Contains(got, "└") {
		t.Fatalf("preview disabled: %q", got)
	}
	calls[19].OutputIncomplete = true
	if got := render(); !strings.Contains(got, "read · incomplete") {
		t.Fatalf("incomplete result lost: %q", got)
	}
	calls[19].Status, calls[19].Error = "failed", "read: not found"
	if got := render(); !strings.Contains(got, "read · not found") {
		t.Fatalf("hidden failure: %q", got)
	}
}
