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
		check(p.stepRows(first, start), "Code Mode", " · 2 calls")
		first.Status, first.Finished, first.DurationMS = "succeeded", start.Add(18*time.Millisecond), 18
		check(p.stepDetail(first, start), "Script", " · 2 calls · 18 ms")
		check(p.sectionSummary(cells[:1]), "Code Mode", " · 1 script · 18 ms")
		check(p.sectionSummary(cells), "Code Mode", " · 2 scripts · 2s")
		first.Status = "cancelled"
		check(p.sectionSummary(cells), "Code Mode", " · 1 cancelled · 2 scripts · 2s")
		for width := 1; width <= 40; width++ {
			p.width = width
			row := stripStyles(p.sectionSummary(cells)[0])
			if widthOf(row) > width || width >= widthOf("↳ 1 cancelled ▸") && !strings.Contains(row, "1 cancelled") {
				t.Fatalf("invalid summary at width %d: %q", width, row)
			}
		}
	}
}

func TestExecutionSectionPreferenceAndCompletion(t *testing.T) {
	a := testApp(t)
	a.configureUI()
	first := session.ToolActivity{ID: "first", CallID: "one", Name: "read", Title: "Read", Status: "succeeded"}
	a.onToolActivity(first)
	a.view.message("assistant", "After inspecting the file.")
	parent := session.ToolActivity{ID: "second", CallID: "two", Name: "codemode", Title: "Code Mode", Arguments: `{"code":"return await tools.bash({command:'pwd'})"}`, CallCount: 1, ScriptID: "script", Status: "running"}
	child := session.ToolActivity{ID: "child", CallID: "three", Name: "bash", Title: "Bash", ParentToolCallID: "two", ScriptID: "script", Status: "running", Output: "marker"}
	a.onToolActivity(parent)
	a.onToolActivity(child)
	v := &a.view
	if !v.folded("second") || !v.folded(scriptKey(parent)) || strings.Contains(strings.Join(a.pane().rows, "\n"), "marker") {
		t.Fatal("running section and script should start collapsed")
	}
	a.host.Config.TUI.ExpandSteps = true
	a.configureUI()
	if !v.folded("first") || v.folded("second") || v.section("child") != "second" {
		t.Fatal("automatic expansion should only open the live section")
	}
	a.handle(key{code: "ctrl-o"})
	if !v.folded("first") || !v.folded("second") || len(v.stepRows(child, time.Now())) != 0 {
		t.Fatal("toggle crossed an assistant message")
	}
	child.Status = "failed"
	parent.Status = "succeeded"
	a.onToolActivity(child)
	a.onToolActivity(parent)
	if !v.folded("child") || len(a.toolGroup) != 0 {
		t.Fatal("completion reset explicit fold")
	}
	a.handle(key{code: "ctrl-o"})
	if v.folded("child") || !v.folded(scriptKey(parent)) || len(v.stepRows(child, time.Now())) != 0 {
		t.Fatal("opening the section also opened the completed script")
	}
	a.chooseSteps()
	a.handle(key{code: "enter"})
	if v.folded("child") || !strings.Contains(strings.Join(v.stepRows(parent, time.Now()), ""), "tools.bash") {
		t.Fatal("could not reopen script")
	}
	a.host.Config.TUI.ExpandSteps = false
	a.configureUI()
	if !v.folded("first") || v.folded("second") {
		t.Fatal("preference replaced manual choice")
	}
}

func TestStepsCloseToOneSummaryAtMessageBoundary(t *testing.T) {
	a := testApp(t)
	a.host.Config.TUI.ExpandSteps = true
	a.configureUI()
	start := time.Now()
	data, _ := json.Marshal(model.StreamPart{ProviderMetadata: model.ProviderMetadata{ReasoningSummary: []string{"Checking files"}}})
	for i := range 2 {
		a.onRunEvent(runEvent{event: core.Event{At: start.Add(time.Duration(i) * time.Millisecond), Kind: "reasoning_end", Data: data}})
	}
	parent := session.ToolActivity{CallID: "script", ScriptID: "s", Name: "codemode", Title: "Code Mode", CallCount: 1, Started: start, Status: "running"}
	child := session.ToolActivity{CallID: "nested", ScriptID: "s", ParentToolCallID: "script", Name: "bash", Started: start, Status: "running", Output: "nested text"}
	direct := session.ToolActivity{CallID: "cmd", Name: "bash", Started: start, Status: "running"}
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
	screen := strings.Join(a.pane().rows, "\n")
	if strings.Contains(screen, "nested text") || !strings.Contains(screen, "Script · 1 call") {
		t.Fatalf("completed sibling did not close: %q", screen)
	}
	direct.Status, direct.Finished = "failed", start.Add(3*time.Second)
	a.onToolActivity(direct)
	a.view.message("user", "Delivered steering")
	a.view.rebuild()
	screen = stripStyles(a.view.buf.String())
	if !strings.Contains(screen, "↳ Ran 1 script, 1 command · 1 failed · 3 steps · 3s ▸") ||
		strings.Count(screen, "▸") != 1 || strings.Contains(screen, "nested text") || !strings.Contains(screen, "Delivered steering") {
		t.Fatalf("settled steps: %q", screen)
	}
	a.onToolActivity(session.ToolActivity{CallID: "next", Name: "bash", Status: "running"})
	if a.view.folded("next") || !a.view.folded("cmd") {
		t.Fatal("new tool reopened the previous section")
	}
}

func TestOutputViewerFollowsActiveCallUntilScrolled(t *testing.T) {
	a := testApp(t)
	a.view.height = 9
	activity := session.ToolActivity{ID: "live", CallID: "command", Name: "bash", Status: "running"}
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

func TestBashOutputTailAndCopy(t *testing.T) {
	a := testApp(t)
	for _, n := range []int{9, 10, 11, 14} {
		var body strings.Builder
		for i := 1; i <= n; i++ {
			fmt.Fprintf(&body, "entry%02d\n", i)
		}
		tool := session.ToolActivity{ID: "command", CallID: "cmd", Name: "bash", Status: "running", Output: body.String(), OutputBytes: int64(body.Len())}
		rows := strings.Join(a.view.toolRows(tool, time.Now()), "\n")
		if strings.Count(rows, "entry") != min(10, n) || !strings.Contains(rows, fmt.Sprintf("entry%02d", n)) || strings.Contains(rows, "entry01") != (n <= 10) || strings.Contains(rows, fmt.Sprintf("%d lines", n)) != (n > 10) {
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
