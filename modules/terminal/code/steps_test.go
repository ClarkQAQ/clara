package terminal

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	session "clara/internal/selected/coding/code/store"
	"clara/pkg/core"
	"clara/pkg/model"
	"clara/pkg/tui"
)

func TestFoldedStepsUseActivityLayout(t *testing.T) {
	start := time.Now()
	first := session.ToolActivity{CallID: "one", ScriptID: "a", Name: "codemode", Title: "Code Mode", Status: "running", CallCount: 2, Started: start}
	second := session.ToolActivity{CallID: "two", ScriptID: "b", Name: "codemode", Title: "Code Mode", Status: "succeeded", Finished: start.Add(2 * time.Second)}
	cells := []session.Cell{{Tool: &first}, {Tool: &second}}
	for _, color := range []bool{false, true} {
		p := painter{Screen: tui.Screen{Width: 72, Color: color}}
		check := func(rows []string, title, details string) {
			t.Helper()
			want := p.Style(tui.Dim, "↳ ") + title + p.Style(tui.Dim, details+" ▸")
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
			p.Width = width
			row := tui.StripStyles(p.sectionSummary(cells)[0])
			if tui.Width(row) > width || width >= tui.Width("↳ 1 cancelled ▸") && !strings.Contains(row, "1 cancelled") {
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
	if v.folded("second") || v.folded(scriptKey(parent)) || !strings.Contains(strings.Join(a.pane().Rows, "\n"), "marker") {
		t.Fatal("running script missing")
	}
	child.Status, parent.Status, parent.Output = "succeeded", "succeeded", "short result"
	a.onToolActivity(child)
	a.onToolActivity(parent)
	check := func(expanded bool) {
		t.Helper()
		var screen string
		if v.pager != nil {
			screen = tui.StripStyles(strings.Join(v.pager.index.Rows(), "\n"))
		} else {
			v.rebuild()
			screen = tui.StripStyles(v.Buffer.String())
		}
		for _, want := range []string{"first result", "After inspecting", "● Tools(return await tools.shell({command:'pwd'})) · 1 call", "tools.shell", "  └ short result"} {
			if strings.Count(screen, want) != 1 {
				t.Fatalf("missing or duplicated %q in %q", want, screen)
			}
		}
		if (v.pager != nil) != expanded || strings.Contains(screen, "    shell") != expanded ||
			strings.Contains(screen, "marker") != expanded || strings.Contains(screen, "sixth result") != expanded {
			t.Fatalf("expanded=%v: %q", expanded, screen)
		}
	}
	check(false)
	a.handle(tui.Key{Code: "ctrl-o"})
	check(true)
	a.handle(tui.Key{Code: "ctrl-o"})
	check(false)
	a.chooseSteps()
	a.handle(tui.Key{Code: "enter"})
	if v.folded("child") || !v.folded(scriptKey(parent)) || len(v.stepDetail(child, time.Now())) != 0 {
		t.Fatal("manual script fold affected the section")
	}
	a.toggleOutputs()
	check(true)
	a.toggleOutputs()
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
	if !strings.Contains(strings.Join(a.pane().Rows, "\n"), "nested text") {
		t.Fatal("active script hidden")
	}
	child.Status = "failed"
	parent.Status, parent.Finished = "succeeded", start.Add(time.Second)
	a.onToolActivity(child)
	a.onToolActivity(parent)
	screen := tui.StripStyles(strings.Join(a.pane().Rows, "\n"))
	if strings.Contains(screen, "nested text") || !strings.Contains(screen, "● Tools() · 1 call") || !strings.Contains(screen, "└ shell · failed") {
		t.Fatalf("completed sibling did not retain its call: %q", screen)
	}
	direct.Status, direct.Finished = "failed", start.Add(3*time.Second)
	a.onToolActivity(direct)
	a.view.message("user", "Delivered steering")
	a.view.rebuild()
	screen = tui.StripStyles(a.view.Buffer.String())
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
	screen = tui.StripStyles(a.view.Buffer.String())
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
	a.view.Height = 9
	activity := session.ToolActivity{ID: "live", CallID: "command", Name: "shell", Status: "running"}
	activity.AppendOutput(0, strings.Repeat("initial\n", 20)+"tick 1\n")
	a.openOutput(&picker{kind: "outputs", items: []choice{{id: "live"}}, outputs: []session.ToolActivity{activity}})
	if !strings.Contains(strings.Join(a.previewRows(), "\n"), "tick 1") {
		t.Fatal("missing live tail")
	}
	a.handle(tui.Key{Code: "home"})
	activity.AppendOutput(activity.OutputBytes, "tick 2\n")
	a.onToolActivity(activity)
	if strings.Contains(strings.Join(a.previewRows(), "\n"), "tick 2") || !strings.HasSuffix(a.picker.preview, "tick 2\n") {
		t.Fatal("reading position changed or output stopped")
	}
	a.handle(tui.Key{Code: "end"})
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
	a.view.Output = &out
	text := "完整\n末尾"
	a.picker = &picker{kind: "output", preview: text}
	a.handle(tui.Key{Code: "text", Text: "y"})
	if !strings.Contains(out.String(), base64.StdEncoding.EncodeToString([]byte(text))) {
		t.Fatal("copy did not use complete data")
	}
}

func TestOverlappingScriptsAndRepeatedCallIDs(t *testing.T) {
	p := painter{Screen: tui.Screen{Width: 96}, outputsExpanded: true}
	parent := func(run, call string) session.ToolActivity {
		return session.ToolActivity{ID: run + ":" + call, CallID: call, ScriptID: "same", Name: "codemode", Arguments: "source-" + run + call, Status: "succeeded"}
	}
	child := func(run, call, name string) session.ToolActivity {
		return session.ToolActivity{ID: run + ":" + name, CallID: name, ParentToolCallID: call, ScriptID: "same", Name: name, Status: "succeeded", Output: "result-" + run + name}
	}
	calls := []session.ToolActivity{
		parent("one", "A"), parent("one", "B"), child("one", "B", "read"),
		child("one", "A", "clara__plan__update"), child("one", "A", "clara__context__list"),
		parent("two", "A"), child("two", "A", "read"),
	}
	p.paintCells(toolCells(calls))
	body := p.Buffer.String()
	for _, want := range []string{"source-oneA", "result-oneclara__plan__update", "result-oneclara__context__list", "source-oneB", "result-oneread", "source-twoA", "result-tworead"} {
		_, tail, ok := strings.Cut(body, want)
		if !ok || strings.Count(p.Buffer.String(), want) != 1 {
			t.Fatalf("missing or duplicate %q in %s", want, p.Buffer.String())
		}
		body = tail
	}
}

func TestPagerFreezesRunningOutputThroughCompletionAndResize(t *testing.T) {
	a := testApp(t)
	a.configureUI()
	var out bytes.Buffer
	a.view.Output = &out
	a.view.Height = 12
	a.editor.replace("unsent")
	cmd := session.ToolActivity{ID: "run:cmd", CallID: "cmd", Name: "shell", Status: "running"}
	log := "start\n" + strings.Repeat("line\n", 4000) + "tail\n"
	if err := a.conv.Store.AppendCommandOutput(cmd.ID, 0, log); err != nil {
		t.Fatal(err)
	}
	cmd.AppendOutput(0, log)
	a.onToolActivity(cmd)
	draw := func() string {
		t.Helper()
		out.Reset()
		if err := a.draw(); err != nil {
			t.Fatal(err)
		}
		return tui.StripStyles(out.String())
	}
	draw()
	a.handle(tui.Key{Code: "ctrl-o"})
	if got := draw(); !strings.Contains(got, "tail") || strings.Contains(got, "unsent") {
		t.Fatalf("opened pager: %q", got)
	}
	if err := a.conv.Store.AppendCommandOutput(cmd.ID, cmd.OutputBytes, "more\n"); err != nil {
		t.Fatal(err)
	}
	cmd.AppendOutput(cmd.OutputBytes, "more\n")
	a.onToolActivity(cmd)
	if got := draw(); got != "" {
		t.Fatalf("live output changed frozen screen: %q", got)
	}
	cmd.Status = "succeeded"
	a.onToolActivity(cmd)
	a.conv.Store.FinishCommandOutput(cmd.ID)
	a.view.Width, a.view.Height = 50, 9
	if got := draw(); !strings.Contains(got, "tail") || strings.Contains(got, "more") || strings.Contains(got, "?1049h") {
		t.Fatalf("resize lost the snapshot: %q", got)
	}
	a.handle(tui.Key{Code: "home"})
	if got := draw(); !strings.Contains(got, "start") || !strings.Contains(got, "Page 1/") {
		t.Fatalf("missing original log: %q", got)
	}
	a.handle(tui.Key{Code: "ctrl-o"})
	if got := draw(); strings.Contains(got, "start") || strings.Contains(got, "Ctrl+O") || !strings.Contains(got, "more") || !strings.Contains(got, "unsent") {
		t.Fatalf("restoring composer: %q", got)
	}
}
