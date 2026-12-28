package terminal

import (
	"strings"
	"testing"
	"time"

	session "clara/internal/store/code"
)

func TestScriptRowsGroupCodeCallsAndResult(t *testing.T) {
	start := time.Unix(70, 0)
	parent := session.ToolActivity{
		Name: "codemode", Status: "running", Started: start,
		Arguments: `{"code":"const s = await tools.bash({command: 'pwd'})\nreturn s.output"}`,
	}
	children := []session.ToolActivity{
		{Name: "bash", Detail: "pwd", Status: "running", Started: start.Add(time.Second), Output: "live"},
		{Name: "read", Detail: "file.txt", Status: "succeeded", DurationMS: 3, Output: "private to script"},
	}
	p := painter{width: 80, color: true}
	render := func() string {
		return stripStyles(strings.Join(p.scriptRows(parent, children, start.Add(1200*time.Millisecond)), "\n"))
	}
	live := render()
	if !strings.Contains(live, "Tools · 2 calls · 1.2s\n") || !strings.Contains(live, "└ live") ||
		strings.Contains(live, "200ms") || strings.Contains(live, "read 3ms") {
		t.Fatalf("live preview:\n%s", live)
	}
	parent.Status, parent.Output, parent.DurationMS = "succeeded", "done", 1294
	children[0].Status, children[0].Output, children[0].DurationMS = "succeeded", "child log", 285
	const preview = `  ┌ Tools · 2 calls · 1.3s
  │ const s = await tools.bash({command: 'pwd'})
  │ return s.output
  └ done
`
	if got := render(); got != preview {
		t.Fatalf("script preview:\n%q", got)
	}
	p.outputsExpanded = true
	full := render()
	for _, token := range []string{
		"┌ Tools · 2 calls · 1.3s\n",
		"│ bash pwd · 285ms\n  │   └ child log",
		"│ read file.txt · 3ms\n  │   └ private to script",
		"│ done\n  └",
	} {
		if !strings.Contains(full, token) {
			t.Fatalf("missing %q in expanded output:\n%s", token, full)
		}
	}
	p.outputsExpanded = false
	if got := render(); got != preview {
		t.Fatalf("did not restore preview:\n%q", got)
	}
}

func TestScriptRowsColorNamesByStatus(t *testing.T) {
	parent := session.ToolActivity{Name: "codemode", Status: "running"}
	children := []session.ToolActivity{
		{Name: "bash", Status: "succeeded", DurationMS: 41},
		{Name: "grep", Status: "failed", DurationMS: 16, Error: "invalid argument"},
		{Name: "read", Status: "running"},
	}
	p := painter{width: 80, color: true}
	preview := strings.Join(p.scriptRows(parent, children, time.Time{}), "\n")
	if !strings.Contains(preview, accent+"Tools") || stripStyles(preview) != "  ┌ Tools · 3 calls\n  └ grep · invalid argument\n" {
		t.Fatalf("expected only the heading and error: %q", preview)
	}
	p.outputsExpanded = true
	raw := strings.Join(p.scriptRows(parent, children, time.Time{}), "\n")
	for _, name := range []string{accent + "Tools", "\x1b[32mbash", red + "grep", accent + "read"} {
		if !strings.Contains(raw, name) {
			t.Fatalf("missing colored name %q in %q", name, raw)
		}
	}
	body := stripStyles(raw)
	if !strings.Contains(body, "grep · failed · 16ms") || strings.Contains(body, "running") || strings.Contains(body, "ok") || strings.Contains(body, " · js") {
		t.Fatalf("unexpected script labels: %q", body)
	}
}

func TestToolRowsUseWrappedOutputForPreview(t *testing.T) {
	count := 2
	p := painter{width: 44, previewLines: &count, outputKey: "Ctrl+G"}
	tool := session.ToolActivity{Name: "read", Status: "succeeded", DurationMS: 30, Output: strings.Repeat("中文", 30)}
	render := func() string { return strings.Join(p.toolRows(tool, time.Time{}), "\n") }
	preview := render()
	if strings.Count(preview, "中文") != 20 || !strings.Contains(preview, "… 1 more line · Ctrl+G to expand") {
		t.Fatalf("wrapped preview: %s", preview)
	}
	count = 0
	if got := render(); strings.Contains(got, "中文") {
		t.Fatalf("output visible with preview disabled: %s", got)
	}
	p.outputsExpanded = true
	if got := render(); strings.Count(got, "中文") != 30 || strings.Contains(got, "Ctrl+G") {
		t.Fatalf("expanded output: %s", got)
	}
}

func TestLiveToolRowsRecoverLongOutputAndRefresh(t *testing.T) {
	a := testApp(t)
	p := painter{width: 72, home: a.host.Config.Home}
	start := time.Unix(20, 0)
	parent := session.ToolActivity{CallID: "script", Name: "codemode", Status: "running", Started: start}
	data := "first\n" + strings.Repeat("完整行\n", 3000) + "last\n"
	ref, err := a.conv.Store.Put(t.Context(), data)
	if err != nil {
		t.Fatal(err)
	}
	child := session.ToolActivity{
		CallID: "child", ParentToolCallID: parent.CallID, Name: "bash", Status: "succeeded",
		Output: session.CommandPreview(data), OutputRef: ref, OutputKnown: true, OutputBytes: int64(len(data)),
	}
	render := func(at time.Duration) string {
		rows := p.scriptRows(parent, []session.ToolActivity{child}, start.Add(at))
		for _, line := range rows {
			if widthOf(line) > p.width {
				t.Fatalf("line exceeds width %d: %q", p.width, line)
			}
		}
		return strings.Join(rows, "\n")
	}
	if got := render(time.Second); got != "  ┌ Tools · 1 call · 1.0s\n  └ last\n" {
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
	p.width = 10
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
		{Name: "bash", Detail: "echo 命令", Status: "cancelled", Output: "partial", OutputIncomplete: true},
	}
	for _, color := range []bool{false, true} {
		for _, expanded := range []bool{false, true} {
			p := painter{color: color, outputsExpanded: expanded}
			for p.width = 1; p.width <= 48; p.width++ {
				rows := p.scriptRows(parent, children, time.Time{})
				for _, line := range rows {
					if widthOf(stripStyles(line)) > p.width || !color && strings.Contains(line, "\x1b") {
						t.Fatalf("invalid line at width %d: %q", p.width, line)
					}
				}
				if !expanded && len(rows) > 5 {
					t.Fatalf("preview too long at width %d: %q", p.width, rows)
				}
				if p.width == 48 {
					body := stripStyles(strings.Join(rows, "\n"))
					if strings.Count(body, parent.Error) != 1 || strings.ContainsAny(body, "✓✗○") || strings.Contains(body, "cancelled") {
						t.Fatalf("script errors lost or duplicated:\n%s", body)
					}
					if !strings.Contains(body, "2 calls · failed") {
						t.Fatalf("missing script failure: %q", body)
					}
					if !expanded && (strings.Contains(body, "read") || strings.Contains(body, "bash")) {
						t.Fatalf("child calls in preview: %q", body)
					}
					for _, detail := range []string{"read " + children[0].Arguments + " · failed · 3ms", "bash echo 命令", "missing file", "incomplete"} {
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
		{Name: "bash", Status: "failed", ExitCode: &exitCode, Error: "exit 7"},
		{Name: "exec_command", Status: "background"},
	}
	p := painter{width: 64}
	for _, expanded := range []bool{false, true} {
		p.outputsExpanded = expanded
		body := strings.Join(p.scriptRows(parent, children, time.Time{}), "\n")
		want := "└ bash · exit 7"
		if expanded {
			want = "│ bash · failed · exit 7"
		}
		if !strings.Contains(body, want) || strings.Contains(body, "exec_command") != expanded || strings.Contains(body, "background") || strings.Contains(body, "ok") {
			t.Fatalf("unexpected script status: %q", body)
		}
	}
}

func TestToolRowsOrphanKeepsErrorsWithoutPreview(t *testing.T) {
	a := testApp(t)
	count := 0
	p := painter{width: 35, home: a.host.Config.Home, previewLines: &count}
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
			if widthOf(row) > p.width {
				t.Fatalf("orphan exceeds width: %q", row)
			}
		}
		return strings.Join(rows, "\n")
	}
	if got := render(); !strings.Contains(got, "Read(test.txt)") || !strings.Contains(got, tool.Error) || !strings.Contains(got, "Ctrl+O") || strings.Contains(got, "last detail") {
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
	p := painter{width: 65, color: true, outputKey: "Ctrl+G"}
	render := func() string {
		return stripStyles(strings.Join(p.scriptRows(parent, calls, time.Time{}), "\n"))
	}
	preview := render()
	if strings.Count(preview, "\n") != 4 || !strings.Contains(preview, "20 calls · 742ms\n") ||
		!strings.Contains(preview, "1,…") || !strings.Contains(preview, "└ first result…") ||
		strings.Contains(preview, "read") || strings.Contains(preview, "raw output") || strings.Contains(preview, "last result") {
		t.Fatalf("preview: %q", preview)
	}
	p.outputsExpanded = true
	if got := render(); strings.Count(got, "2,") != 50 || strings.Count(got, "raw output") != len(calls) || strings.Count(got, "read · 3ms") != len(calls) ||
		!strings.Contains(got, "last result") || strings.Contains(got, "Ctrl+G") {
		t.Fatalf("expanded: %q", got)
	}
	p.outputsExpanded = false
	p.previewLines = new(int)
	if got := render(); strings.Contains(got, "first result") {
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
