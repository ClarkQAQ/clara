package coding

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	session "clara/internal/selected/coding/code/store"
	"clara/pkg/core/prompt"
	"clara/pkg/model"
)

func TestCodeModeResumeAfterReopeningSession(t *testing.T) {
	for _, key := range []string{"HOME", "XDG_CACHE_HOME", "LocalAppData"} {
		t.Setenv(key, t.TempDir())
	}
	const script = `
const reports = await Promise.all(["first","second"].map(name =>
  tools.clara.subagent.spawn({name, task:"Check " + name, once:true,
    schema:{type:"object", properties:{checked:{type:"string"}}, required:["checked"]}})))
if (reports.some(r => !r.result?.checked)) throw Error(JSON.stringify(reports))
const content = reports.map(r => r.result.checked).join("\n") + "\n"
await tools.write({path:"report.md", content})
const opened = await tools.clara.terminal.open({name:"checks", command:"echo opened >> audit.txt"})
await tools.clara.terminal.send({window:"checks", keys:["echo before >> audit.txt","Enter"]})
const answers = await tools.clara__question__ask({questions:[{id:"next",text:"Proceed with the checks?"}]})
const roster = await tools.clara.subagent.list({archived:true})
if (roster.agents.length!==2 || roster.agents.some(x=>!x.archived || !x.conversation)) throw Error(JSON.stringify(roster))
const first = await tools.clara.subagent.answer({name:"first"})
if (!first.result) throw Error(JSON.stringify(first))
const sent = await tools.clara.terminal.send({window:"checks", keys:["echo after >> audit.txt","Enter"]})
return {answer:answers[0].answer, same:opened.terminal === sent.terminal, audit:await tools.read({path:"audit.txt"})}`

	both := make(chan struct{})
	var parents, children atomic.Int32
	language := fixtureModel{reply: func(call model.Call) (*model.Response, error) {
		if strings.Contains(session.Text(call.Prompt[len(call.Prompt)-1]), "Return only a JSON object matching this schema") {
			n := children.Add(1)
			if n == 2 {
				close(both)
			}
			select {
			case <-both:
			case <-time.After(4 * time.Second):
				return nil, fmt.Errorf("children did not overlap")
			}
			brief := session.Text(call.Prompt[len(call.Prompt)-1])
			for _, name := range []string{"first", "second"} {
				if strings.Contains(brief, "Check "+name) {
					return demoText(`{"checked":"` + name + `"}`), nil
				}
			}
			return nil, fmt.Errorf("missing child assignment")
		}
		switch parents.Add(1) {
		case 1:
			return toolReply("codemode", map[string]string{"code": script}, 1), nil
		case 2:
			outputs := taskToolOutputs(call.Prompt)
			if len(outputs) == 0 {
				return nil, fmt.Errorf("no script output after reopening")
			}
			var result struct {
				Answer, Audit string
				Same          bool
			}
			last := outputs[len(outputs)-1]
			if err := json.Unmarshal([]byte(last), &result); err != nil {
				return nil, fmt.Errorf("decode resumed script output %q: %w", last, err)
			}
			if result.Answer != "continue" || !result.Same || !slices.Equal(strings.Fields(result.Audit), []string{"opened", "before", "after"}) {
				return nil, fmt.Errorf("unexpected resumed script output %q", last)
			}
			return demoText("Checks complete."), nil
		}
		return nil, fmt.Errorf("unexpected extra parent request")
	}}

	c, host := testHost(t, t.TempDir(), language)
	windows := c.TerminalManager
	defer func() {
		if err := windows.Destroy(context.Background()); err != nil {
			t.Error(err)
		}
	}()
	finish(t, c, prompt.Execute, "Run both checks.")
	pending := c.Store.PendingQuestions()
	if len(pending) != 1 || !pending[0].Sync || len(pending[0].Questions) != 1 || parents.Load() != 1 || children.Load() != 2 {
		t.Fatalf("before reopen: parents %d children %d questions %+v", parents.Load(), children.Load(), pending)
	}
	assertFile := func(name, want string) {
		t.Helper()
		b, err := os.ReadFile(filepath.Join(c.Workspace.Cwd, name))
		if err != nil || !slices.Equal(strings.Fields(string(b)), strings.Fields(want)) {
			t.Fatalf("%s: got %q, want %q, err %v", name, b, want, err)
		}
	}
	assertFile("report.md", "first second")
	assertFile("audit.txt", "opened before")
	opened := windowCall(t, c, `{"op":"read","window":"checks"}`)
	if !opened.Running || opened.Terminal == "" {
		t.Fatalf("missing terminal %+v", opened)
	}
	if err := c.Compact(t.Context(), prompt.Execute); err != nil {
		t.Fatal(err)
	}
	id := c.Session.ID()
	if err := c.Close(); err != nil {
		t.Fatal(err)
	}

	// A repeated write would overwrite this change even if the report bytes matched.
	writeTestFile(t, c.Workspace.Cwd, "report.md", "first\nsecond\nreviewed\n")
	store, err := session.Open(host.Config.Home, id, c.Workspace.Root)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 12*time.Second)
	defer cancel()
	resumed, err := host.Open(ctx, c.Workspace, store, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := resumed.Close(); err != nil {
			t.Error(err)
		}
	})
	windows = resumed.TerminalManager
	restored := store.PendingQuestions()
	if len(restored) != 1 || restored[0].ID != pending[0].ID || len(restored[0].Questions) != 1 || restored[0].Questions[0].ItemID != pending[0].Questions[0].ItemID {
		t.Fatalf("question changed on reopen: %+v", restored)
	}
	answer := restored[0].Answer(map[string]string{"next": "continue"})
	run, err := resumed.StartAnswer(ctx, prompt.Execute, restored[0], answer)
	if err != nil {
		t.Fatal(err)
	}
	result, err := run.Wait(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if result.Response.Content.Text() != "Checks complete." || parents.Load() != 2 || children.Load() != 2 || len(store.PendingQuestions()) != 0 {
		t.Fatalf("after answer: parents %d children %d text %q questions %+v", parents.Load(), children.Load(), result.Response.Content.Text(), store.PendingQuestions())
	}
	assertFile("report.md", "first second reviewed")
	assertFile("audit.txt", "opened before after")
	window := windowCall(t, resumed, `{"op":"read","window":"checks"}`)
	if window.Terminal != opened.Terminal || !window.Running {
		t.Fatalf("terminal changed on resume: %+v -> %+v", opened, window)
	}
	turns, err := store.Turns()
	if err != nil || len(turns) != 2 {
		t.Fatalf("turns %d, err %v", len(turns), err)
	}
	count := map[string]int{}
	for _, turn := range turns {
		for _, cell := range turn.Cells {
			if cell.Tool != nil {
				count[cell.Tool.Name]++
			}
			if cell.Kind == "assistant" && cell.QuestionItemID != "" {
				count["question"]++
			}
		}
	}
	for name, n := range map[string]int{"clara__subagent__spawn": 2, "write": 1, "clara__terminal__open": 1, "clara__terminal__send": 2, "question": 1} {
		if count[name] != n {
			t.Fatalf("unexpected activity counts: %+v", count)
		}
	}
}
