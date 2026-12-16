package prompt_test

import (
	"bytes"
	"context"
	"encoding/json"
	"reflect"
	"slices"
	"strings"
	"testing"

	"clara/pkg/core"
	"clara/pkg/core/prompt"
	"clara/pkg/model"
)

func restored(t *testing.T, window prompt.Window) prompt.Window {
	t.Helper()
	body, err := window.Marshal()
	if err != nil {
		t.Fatal(err)
	}
	out, err := prompt.LoadWindow(body)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func TestJournalPinsInputsAndReusesModeWorkflows(t *testing.T) {
	history := []model.Message{submission("first")}
	config := prompt.Config{Mode: prompt.Plan, Tools: []core.AgentTool{namedTool("read"), namedTool("request_user_input")}}
	skills := prompt.Fragment{Kind: "skills", Source: "private", Role: model.MessageRoleUser, Text: "initial skills"}
	rules := prompt.Fragment{Kind: "skills", Source: "prompt", Role: model.MessageRoleDeveloper, Text: "skill policy"}
	current := append(prompt.Policy(config), skills, rules)
	first, w, err := (prompt.Window{}).PrepareWithBase(history, current, "core")
	if err != nil {
		t.Fatal(err)
	}
	raw, err := w.Marshal()
	if err != nil || bytes.Count(raw, []byte("initial skills")) != 1 {
		t.Fatalf("duplicate snapshot in checkpoint: %v", err)
	}
	config.Mode = prompt.Execute
	current = append(prompt.Policy(config), skills, rules)
	edits := []prompt.InputSnapshot{
		{At: 1, Role: model.MessageRoleUser, Kinds: []string{"skills"}},
		{At: 2, Fragments: []prompt.Fragment{skills}},
	}
	history = append(history, submission("steer A"), submission("steer B"))
	second, w, err := restored(t, w).PrepareInputs(history, current, "core", edits)
	if err != nil || !reflect.DeepEqual(first, second[:len(first)]) {
		t.Fatal("old prefix moved", err)
	}
	body := windowText(second[len(first):])
	parts := strings.Split(body, "steer A")
	if len(parts) != 2 || !strings.Contains(parts[0], "Current mode: execute") || !strings.Contains(parts[0], "no longer applies") || !strings.Contains(parts[1], "initial skills") || strings.Contains(body, "skill policy") {
		t.Fatal("misplaced batch updates", body)
	}
	config.Mode = prompt.Plan
	current = append(prompt.Policy(config), skills, rules)
	history = append(history, submission("plan again"))
	third, w, err := restored(t, w).PrepareWithBase(history, current, "core")
	if err != nil || !reflect.DeepEqual(second, third[:len(second)]) {
		t.Fatal("mode return modified earlier context", err)
	}
	delta := windowText(third[len(second):])
	if !strings.Contains(delta, "Current mode: plan") || strings.Contains(delta, "# Plan Mode") || strings.Count(windowText(third), "# Plan Mode") != 1 {
		t.Fatal("replayed a workflow", delta)
	}
	again, _, err := restored(t, w).PrepareWithBase(history, current, "core")
	if err != nil || !reflect.DeepEqual(third, again) {
		t.Fatal("mode restore changed projection", err)
	}
}

func TestLiveContextAndProjection(t *testing.T) {
	live := prompt.Fragment{Role: model.MessageRoleDeveloper, Kind: "identity", Source: "profile", Lifecycle: "live", Text: "test@example.test"}
	history := []model.Message{submission("hello")}
	one, w, err := (prompt.Window{}).PrepareWithBase(history, []prompt.Fragment{live}, "base")
	if err != nil {
		t.Fatal(err)
	}
	w.Observe(one, nil, "model")
	raw, err := json.Marshal(w)
	if err != nil || bytes.Contains(raw, []byte(live.Text)) {
		t.Fatal("live text entered checkpoint", err)
	}
	history = append(history, submission("followup"))
	two, w, err := restored(t, w).PrepareWithBase(history, []prompt.Fragment{live}, "base")
	if err != nil || !reflect.DeepEqual(one, two[:len(one)]) {
		t.Fatal("live context moved", err)
	}
	report := w.Observe(two, nil, "model")
	if report.MatchingMessages != len(one) || report.Reason != "append" || report.MatchingTokens == 0 || len(report.Changes) != 0 {
		t.Fatal("incorrect hit estimate", report)
	}
	live.Text = "replacement"
	history = append(history, submission("renamed"))
	three, w, err := restored(t, w).PrepareWithBase(history, []prompt.Fragment{live}, "base")
	if err != nil || strings.Contains(windowText(three), "@") || strings.Count(windowText(three), live.Text) != 1 {
		t.Fatal("stale live material", err)
	}
	report = w.Observe(three, nil, "model")
	if report.Reason != "context" || report.MatchingMessages != 0 || len(report.Changes) != 1 {
		t.Fatal("missed changed context", report)
	}
	if report = w.Observe(three, []model.ToolInfo{{Name: "change"}}, "model"); report.Reason != "tools" {
		t.Fatal("missed tool change", report)
	}
	four, _, err := restored(t, w).PrepareWithBase(history, nil, "base")
	if err != nil || strings.Contains(windowText(four), live.Text) {
		t.Fatal("live material survived revocation", err)
	}
}

func TestWindowMigrationCutAndRemap(t *testing.T) {
	history := []model.Message{submission("past"), submission("second"), submission("pending")}
	f := prompt.Fragment{Kind: "account_memory_file", Role: model.MessageRoleUser, Source: "account", Text: "old"}
	_, w, err := (prompt.Window{}).Prepare(history[:1], []prompt.Fragment{f})
	if err != nil {
		t.Fatal(err)
	}
	w.Version = 1
	legacy := restored(t, w)
	f.Text = "recent"
	_, w, err = legacy.Prepare(history[:2], []prompt.Fragment{f})
	if err != nil || w.Version != 2 {
		t.Fatal("upgrade", err)
	}
	f.Text = "future"
	_, w, err = w.Prepare(history, []prompt.Fragment{f})
	if err != nil {
		t.Fatal(err)
	}
	cut, err := restored(t, w).Cut(history, history[:1])
	if err != nil || !cut.Matches(history[:1]) || len(cut.Snapshot) != 1 || cut.Snapshot[0].Text != "old" {
		t.Fatal("later revision appeared after rewind", err)
	}
	if fork, err := w.Cut(history, []model.Message{submission("different")}); err != nil || fork.Version != 0 {
		t.Fatal("fork reused unrelated journal", err)
	}
	handoff := submission("summary")
	handoff.Metadata = &model.MessageMetadata{Kind: "handoff"}
	replacement := []model.Message{handoff, history[2]}
	next, err := w.Remap(replacement, []int{0, 0, 1, 2})
	if err != nil {
		t.Fatal(err)
	}
	request, _, err := next.Prepare(replacement, next.Snapshot)
	if err != nil || !strings.HasPrefix(windowText(request), "recent\nsummary\n") || !strings.HasSuffix(windowText(request), "future\npending\n") {
		t.Fatal("incorrect handoff", windowText(request), err)
	}
}

func TestLazyProviderScheduling(t *testing.T) {
	var reads int
	version := "one"
	provider := prompt.ContextProvider{Lifecycle: "input", Kinds: []string{"skills"},
		Version: func(context.Context) (string, error) { return version, nil },
		Read: func(context.Context) ([]prompt.Fragment, error) {
			reads++
			return []prompt.Fragment{{Kind: "skills", Role: model.MessageRoleUser, Text: version}}, nil
		}}
	prepare := prompt.PrepareProviders(prompt.Config{Mode: prompt.Plan}, provider)
	var step core.PrepareStepFunctionOptions
	history := []model.Message{submission("first")}
	for i := range 4 {
		if i == 2 || i == 3 {
			history = append(history, submission("new"))
		}
		if i == 3 {
			version = "two"
		}
		step.Messages = slices.Clone(history)
		_, result, err := prepare(t.Context(), step)
		if err != nil {
			t.Fatal(err)
		}
		step.ContextState = result.ContextState
		if reads != 1+i/3 {
			t.Fatalf("step %d: unexpected read count %d", i, reads)
		}
	}
}

func TestRemapReinstatesRulesReferencedByAPendingMode(t *testing.T) {
	modes := []prompt.Mode{prompt.Plan, prompt.Execute, prompt.Plan, prompt.Execute}
	runtimes := []string{core.Persistent, core.Ultra, core.Persistent, ""}
	var history []model.Message
	var w prompt.Window
	for i, mode := range modes {
		history = append(history, submission("input "+string(mode)))
		config := prompt.Config{Mode: mode, RuntimeMode: runtimes[i], Tools: []core.AgentTool{namedTool("read"), namedTool("spawn_agent")}}
		msg, next, err := w.Prepare(history, prompt.Policy(config))
		if err != nil {
			t.Fatal(err)
		}
		if strings.Count(windowText(msg), prompt.Default(core.Ultra)) != 1 {
			t.Fatal("Ultra policy missing or repeated after a runtime switch")
		}
		w = restored(t, next)
	}
	handoff := submission("summary")
	handoff.Metadata = &model.MessageMetadata{Kind: "handoff"}
	candidate := append([]model.Message{handoff}, history[2:]...)
	next, err := w.Remap(candidate, []int{0, 0, 1, 2, 3})
	if err != nil {
		t.Fatal(err)
	}
	msg, _, err := restored(t, next).Prepare(candidate, next.Snapshot)
	if err != nil {
		t.Fatal(err)
	}
	text := windowText(msg)
	before, after, ok := strings.Cut(text, "summary")
	if !ok || strings.Contains(before, "# Plan Mode") || !strings.Contains(before, "# Coding workflow") ||
		strings.Count(text, "# Coding workflow") != 1 || strings.Count(after, "# Plan Mode") != 1 || strings.Index(after, "# Plan Mode") > strings.Index(after, "input plan") {
		t.Fatal("missing or misplaced workflow in remapped window")
	}
	if strings.Count(before, prompt.Default(core.Ultra)) != 1 || strings.Contains(after, prompt.Default(core.Ultra)) ||
		strings.Contains(before, prompt.Default(core.Persistent)) || strings.Count(after, prompt.Default(core.Persistent)) != 1 {
		t.Fatal("remapping lost the shared Ultra policy or restored Persistent at the wrong input")
	}
	if strings.Count(before, proactiveNotice) != 1 || strings.Count(after, proactiveNotice) != 1 ||
		strings.Index(after, proactiveNotice) > strings.Index(after, "input plan") {
		t.Fatal("remapping misplaced the Ultra or Persistent delegation notice")
	}
}

func TestUltraReactivationReusesWorkflow(t *testing.T) {
	var history, previous []model.Message
	var w prompt.Window
	config := prompt.Config{Mode: prompt.Execute, Tools: []core.AgentTool{namedTool("spawn_agent")}}
	for i, runtime := range []string{core.Ultra, core.Ultra, "", core.Ultra} {
		activated := runtime == core.Ultra && config.RuntimeMode != core.Ultra
		config.RuntimeMode = runtime
		history = append(history, submission("continue"))
		messages, next, err := w.Prepare(history, prompt.Policy(config))
		if err != nil {
			t.Fatal(err)
		}
		delta := windowText(messages[len(previous):])
		if strings.Contains(delta, proactiveNotice) != activated {
			t.Fatalf("unexpected delegation notice at input %d", i)
		}
		if strings.Count(windowText(messages), prompt.Default(core.Ultra)) != 1 {
			t.Fatal("reactivation dropped or repeated the Ultra workflow")
		}
		previous, w = messages, restored(t, next)
	}
}

func TestWindowPressureAndReplacementDoNotRepeatLargeBodies(t *testing.T) {
	history := []model.Message{submission("old")}
	f := prompt.Fragment{Kind: "workspace_instructions", Source: "host", Role: model.MessageRoleUser, Text: strings.Repeat("a", 4<<20)}
	_, w, err := (prompt.Window{}).Prepare(history, []prompt.Fragment{f})
	if err != nil || w.NeedsCompaction() {
		t.Fatal(err)
	}
	history = append(history, submission("changed"))
	f.Text = strings.Repeat("b", 4<<20)
	_, w, err = w.Prepare(history, []prompt.Fragment{f})
	if err != nil || !w.NeedsCompaction() {
		t.Fatal("window pressure was ignored", err)
	}
	if _, err = w.Marshal(); err == nil {
		t.Fatal("oversized checkpoint accepted")
	}
	_, next, err := w.Prepare(append(history, submission("deleted")), nil)
	if err != nil || next.Entries[len(next.Entries)-1].Changes[0].Fragment.Text != "" {
		t.Fatal("withdrawal re-stored a large fragment", err)
	}
}

func BenchmarkWindowModeSwitch(b *testing.B) {
	config := prompt.Config{Tools: []core.AgentTool{namedTool("read"), namedTool("request_user_input"), namedTool("edit")}}
	base := prompt.Default("base")
	var w prompt.Window
	var history []model.Message
	var previous int
	for _, mode := range []prompt.Mode{prompt.Plan, prompt.Execute} {
		config.Mode = mode
		history = append(history, submission("start"))
		msg, next, err := w.PrepareWithBase(history, prompt.Policy(config), base)
		if err != nil {
			b.Fatal(err)
		}
		next.Observe(msg, nil, "example")
		previous, w = len(msg), next
	}
	raw, err := w.Marshal()
	if err != nil {
		b.Fatal(err)
	}
	config.Mode = prompt.Plan
	fragments := prompt.Policy(config)
	history = append(history, submission("continue"))
	var report prompt.PrefixReport
	var checkpointSize int
	for b.Loop() {
		prior, err := prompt.LoadWindow(raw)
		if err != nil {
			b.Fatal(err)
		}
		messages, next, err := prior.PrepareWithBase(history, fragments, base)
		if err != nil {
			b.Fatal(err)
		}
		report = next.Observe(messages, nil, "example")
		data, err := next.Marshal()
		if err != nil {
			b.Fatal(err)
		}
		checkpointSize = len(data)
	}
	if report.MatchingMessages != previous {
		b.Fatal("lost prefix")
	}
	b.ReportMetric(float64(report.MatchingTokens), "prefix-tokens")
	b.ReportMetric(float64(report.AdditionalTokens), "delta-tokens")
	b.ReportMetric(float64(checkpointSize), "checkpoint-bytes")
}
