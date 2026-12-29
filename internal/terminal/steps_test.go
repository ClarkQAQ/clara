package terminal

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	session "clara/internal/store/code"
	"clara/pkg/core"
	"clara/pkg/model"
)

func TestFoldedStepsUseActivityLayout(t *testing.T) {
	start := time.Now()
	first := session.ToolActivity{CallID: "one", ScriptID: "a", Name: "codemode", Title: "Code Mode", Status: "running", CallCount: 2, Started: start}
	second := session.ToolActivity{CallID: "two", ScriptID: "b", Name: "codemode", Title: "Code Mode", Status: "succeeded", Finished: start.Add(2 * time.Second)}
	cells := []session.Cell{{Tool: &first}, {Tool: &second}}
	for _, color := range []bool{false, true} {
		p := painter{width: 72, color: color}
		check := func(rows []string, title, details string) {
			t.Helper()
			want := p.style(dim, "↳ ") + title + p.style(dim, details+" ▸")
			if len(rows) != 2 || rows[0] != want || rows[1] != "" {
				t.Fatalf("got %q, want %q and a blank line", rows, want)
			}
		}
		first.Status = "running"
		p.folds = map[string]bool{scriptKey(first): true}
		first.Status, first.Finished, first.DurationMS = "succeeded", start.Add(18*time.Millisecond), 18
		check(p.stepDetail(first, start), "Script", " · 2 calls · 18ms")
		check(p.sectionSummary(cells[:1]), "Tools", " · 1 script · 18ms")
		check(p.sectionSummary(cells), "Tools", " · 2 scripts · 2.0s")
		first.Status = "cancelled"
		check(p.sectionSummary(cells), "Tools", " · 1 cancelled · 2 scripts · 2.0s")
		for width := 1; width <= 40; width++ {
			p.width = width
			row := stripStyles(p.sectionSummary(cells)[0])
			if widthOf(row) > width || width >= widthOf("↳ 1 cancelled ▸") && !strings.Contains(row, "1 cancelled") {
				t.Fatalf("invalid summary at width %d: %q", width, row)
			}
		}
	}
}

func TestSessionOutputsAndManualFolds(t *testing.T) {
	a := testApp(t)
	a.configureUI()
	v := &a.view
	a.onToolActivity(session.ToolActivity{ID: "first", CallID: "one", Name: "read", Title: "Read", Status: "succeeded", Output: "first result\n2\n3\n4\n5\nsixth result"})
	a.view.message("assistant", "After inspecting the file.")
	parent := session.ToolActivity{ID: "second", CallID: "two", Name: "codemode", Title: "Code Mode", Arguments: `{"code":"return await tools.shell({command:'pwd'})"}`, CallCount: 1, ScriptID: "script", Status: "running"}
	child := session.ToolActivity{ID: "child", CallID: "three", Name: "shell", Title: "Shell", ParentToolCallID: "two", ScriptID: "script", Status: "running", Output: "marker"}
	a.onToolActivity(parent)
	a.onToolActivity(child)
	if v.folded("second") || v.folded(scriptKey(parent)) || !strings.Contains(strings.Join(a.pane().rows, "\n"), "marker") {
		t.Fatal("running script missing")
	}
	child.Status, parent.Status, parent.Output = "succeeded", "succeeded", "short result"
	a.onToolActivity(child)
	a.onToolActivity(parent)
	check := func(expanded bool) {
		t.Helper()
		v.rebuild()
		screen := stripStyles(v.buf.String())
		for _, want := range []string{"first result", "After inspecting", "● Tools(return await tools.shell({command:'pwd'})) · 1 call", "tools.shell", "  └ short result"} {
			if strings.Count(screen, want) != 1 {
				t.Fatalf("missing or duplicated %q in %q", want, screen)
			}
		}
		if v.outputsExpanded != expanded || strings.Contains(screen, "    shell") != expanded ||
			strings.Contains(screen, "marker") != expanded || strings.Contains(screen, "sixth result") != expanded {
			t.Fatalf("expanded=%v: %q", expanded, screen)
		}
	}
	check(false)
	a.handle(key{code: "ctrl-o"})
	check(true)
	a.handle(key{code: "ctrl-o"})
	check(false)
	a.chooseSteps()
	a.handle(key{code: "enter"})
	if v.folded("child") || !v.folded(scriptKey(parent)) || len(v.stepDetail(child, time.Now())) != 0 {
		t.Fatal("manual script fold affected the section")
	}
	a.host.Config.TUI.ExpandSteps = true
	a.configureUI()
	if !v.folded(scriptKey(parent)) || v.folded("first") {
		t.Fatal("ACP preference reset manual choice")
	}
	a.toggleSteps(scriptKey(parent))
	check(false)
}

func TestStepDetailsSurviveCompletionAndSteering(t *testing.T) {
	a := testApp(t)
	a.host.Config.TUI.ExpandSteps = true
	a.configureUI()
	start := time.Now()
	data, _ := json.Marshal(model.StreamPart{ProviderMetadata: model.ProviderMetadata{ReasoningSummary: []string{"Checking files"}}})
	for i := range 2 {
		a.onRunEvent(runEvent{event: core.Event{At: start.Add(time.Duration(i) * time.Millisecond), Kind: "reasoning_end", Data: data}})
	}
	parent := session.ToolActivity{CallID: "script", ScriptID: "s", Name: "codemode", Title: "Code Mode", CallCount: 1, Started: start, Status: "running"}
	child := session.ToolActivity{CallID: "nested", ScriptID: "s", ParentToolCallID: "script", Name: "shell", Started: start, Status: "running", Output: "nested text"}
	direct := session.ToolActivity{CallID: "cmd", Name: "shell", Started: start, Status: "running"}
	a.onToolActivity(parent)
	a.onToolActivity(child)
	a.onToolActivity(direct)
	if !strings.Contains(strings.Join(a.pane().rows, "\n"), "nested text") {
		t.Fatal("active script hidden")
	}
	child.Status = "failed"
	parent.Status, parent.Finished = "succeeded", start.Add(time.Second)
	a.onToolActivity(child)
	a.onToolActivity(parent)
	screen := stripStyles(strings.Join(a.pane().rows, "\n"))
	if strings.Contains(screen, "nested text") || !strings.Contains(screen, "● Tools() · 1 call") || !strings.Contains(screen, "└ shell · failed") {
		t.Fatalf("completed sibling did not retain its call: %q", screen)
	}
	direct.Status, direct.Finished = "failed", start.Add(3*time.Second)
	a.onToolActivity(direct)
	a.view.message("user", "Delivered steering")
	a.view.rebuild()
	screen = stripStyles(a.view.buf.String())
	if strings.Contains(screen, "Checking files") || strings.Count(screen, "Tools") != 1 || !strings.Contains(screen, "└ shell · failed") || !strings.Contains(screen, "Delivered steering") {
		t.Fatalf("settled steps: %q", screen)
	}
	a.chooseSteps()
	if a.picker == nil || !strings.Contains(a.picker.items[0].label, "Tools") || strings.Contains(a.picker.items[0].label, "Checking files") {
		t.Fatal("hidden reasoning replaced the tool title in /run steps")
	}
	a.picker = nil
	a.toggleSteps("cmd")
	a.view.rebuild()
	screen = stripStyles(a.view.buf.String())
	if !strings.Contains(screen, "↳ Ran 1 script, 1 command · 1 failed · 2 steps · 3.0s ▸") ||
		strings.Count(screen, "▸") != 1 || strings.Contains(screen, "nested text") || !strings.Contains(screen, "Delivered steering") {
		t.Fatalf("manual fold: %q", screen)
	}
	a.onToolActivity(session.ToolActivity{CallID: "next", Name: "shell", Status: "running"})
	if a.view.folded("next") || !a.view.folded("cmd") {
		t.Fatal("new tool reopened the previous section")
	}
}

func TestOutputViewerFollowsActiveCallUntilScrolled(t *testing.T) {
	a := testApp(t)
	a.view.height = 9
	activity := session.ToolActivity{ID: "live", CallID: "command", Name: "shell", Status: "running"}
	activity.AppendOutput(0, strings.Repeat("initial\n", 20)+"tick 1\n")
	a.openOutput(&picker{kind: "outputs", items: []choice{{id: "live"}}, outputs: []session.ToolActivity{activity}})
	if !strings.Contains(strings.Join(a.previewRows(), "\n"), "tick 1") {
		t.Fatal("missing live tail")
	}
	a.handle(key{code: "home"})
	activity.AppendOutput(activity.OutputBytes, "tick 2\n")
	a.onToolActivity(activity)
	if strings.Contains(strings.Join(a.previewRows(), "\n"), "tick 2") || !strings.HasSuffix(a.picker.preview, "tick 2\n") {
		t.Fatal("reading position changed or output stopped")
	}
	a.handle(key{code: "end"})
	activity.AppendOutput(activity.OutputBytes, "tick 3\n")
	a.onToolActivity(activity)
	if !strings.Contains(strings.Join(a.previewRows(), "\n"), "tick 3") {
		t.Fatal("tail did not resume")
	}
	activity.Status = "succeeded"
	var err error
	activity.OutputRef, err = a.conv.Store.Put(t.Context(), activity.Output+"end\n")
	if err != nil {
		t.Fatal(err)
	}
	a.onToolActivity(activity)
	if !strings.HasSuffix(a.picker.preview, "tick 3\nend\n") || !strings.Contains(a.picker.title, "succeeded") {
		t.Fatal("final snapshot was not read")
	}
}

func TestShellOutputTailAndCopy(t *testing.T) {
	a := testApp(t)
	for _, n := range []int{1, 2, 3, 14} {
		var body strings.Builder
		for i := 1; i <= n; i++ {
			fmt.Fprintf(&body, "entry%02d\n", i)
		}
		tool := session.ToolActivity{ID: "command", CallID: "cmd", Name: "shell", Status: "running", Output: body.String(), OutputBytes: int64(body.Len())}
		rows := strings.Join(a.view.toolRows(tool, time.Now()), "\n")
		if strings.Count(rows, "entry") != min(2, n) || !strings.Contains(rows, fmt.Sprintf("entry%02d", n)) || strings.Contains(rows, "entry01") != (n <= 2) || strings.Contains(rows, fmt.Sprintf("%d more line", n-2)) != (n > 2) {
			t.Fatalf("tail %d: %s", n, rows)
		}
	}
	var out bytes.Buffer
	a.view.output = &out
	text := "完整\n末尾"
	a.picker = &picker{kind: "output", preview: text}
	a.handle(key{code: "text", text: "y"})
	if !strings.Contains(out.String(), base64.StdEncoding.EncodeToString([]byte(text))) {
		t.Fatal("copy did not use complete data")
	}
}

func TestOverlappingScriptsAndRepeatedCallIDs(t *testing.T) {
	p := painter{width: 96, outputsExpanded: true}
	parent := func(run, call string) session.ToolActivity {
		return session.ToolActivity{ID: run + ":" + call, CallID: call, ScriptID: "same", Name: "codemode", Arguments: "source-" + run + call, Status: "succeeded"}
	}
	child := func(run, call, name string) session.ToolActivity {
		return session.ToolActivity{ID: run + ":" + name, CallID: name, ParentToolCallID: call, ScriptID: "same", Name: name, Status: "succeeded", Output: "result-" + run + name}
	}
	calls := []session.ToolActivity{
		parent("one", "A"), parent("one", "B"), child("one", "B", "read"),
		child("one", "A", "update_plan"), child("one", "A", "list"),
		parent("two", "A"), child("two", "A", "read"),
	}
	p.paintCells(toolCells(calls))
	body := p.buf.String()
	for _, want := range []string{"source-oneA", "result-oneupdate_plan", "result-onelist", "source-oneB", "result-oneread", "source-twoA", "result-tworead"} {
		_, tail, ok := strings.Cut(body, want)
		if !ok || strings.Count(p.buf.String(), want) != 1 {
			t.Fatalf("missing or duplicate %q in %s", want, p.buf.String())
		}
		body = tail
	}
}

func TestRunningOutputSpillsToNativeHistoryOnce(t *testing.T) {
	a := testApp(t)
	var out bytes.Buffer
	a.view.output = &out
	a.view.height = 12
	a.editor.replace("unsent")
	a.handle(key{code: "ctrl-o"})
	cmd := session.ToolActivity{CallID: "cmd", Name: "shell", Status: "running", Output: "start\n" + strings.Repeat("line\n", 40) + "tail"}
	draw := func() {
		t.Helper()
		if err := a.draw(); err != nil {
			t.Fatal(err)
		}
	}
	a.onToolActivity(cmd)
	draw()
	draw()
	cmd.Output += "\nmore"
	a.onToolActivity(cmd)
	draw()
	if strings.Count(out.String(), "start") != 1 || !strings.Contains(out.String(), "more") || strings.Contains(out.String(), "\x1b[3J") {
		t.Fatalf("unstable live history: %s", out.String())
	}
	cmd.Status = "succeeded"
	a.onToolActivity(cmd)
	out.Reset()
	draw()
	if strings.Count(out.String(), "start") != 1 || strings.Count(out.String(), "line") != 40 || !strings.Contains(out.String(), "unsent") {
		t.Fatalf("completion: %q", out.String())
	}
	a.handle(key{code: "ctrl-o"})
	out.Reset()
	draw()
	if strings.Contains(out.String(), "start") || !strings.Contains(out.String(), "Ctrl+O to expand") || !strings.Contains(out.String(), "more") {
		t.Fatalf("collapse: %q", out.String())
	}
}
