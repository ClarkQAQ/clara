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
	config := prompt.Config{Mode: prompt.Plan, Tools: []core.AgentTool{namedTool("read"), namedTool("clara__question__ask")}}
	skills := prompt.Fragment{Kind: "skills", Source: "private", Role: model.MessageRoleUser, Text: "initial skills"}
	rules := prompt.Fragment{Kind: "skills", Source: "fixture policy", Role: model.MessageRoleDeveloper, Text: "skill policy"}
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
	if err != nil || w.Version != 3 {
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

func TestRemapKeepsPlanUpdateBeforeRetainedInputs(t *testing.T) {
	history := []model.Message{
		submission("start"),
		{Role: model.MessageRoleAssistant, Content: []model.MessagePart{model.TextPart{Text: "finished"}}},
		submission("review"), submission("continue"),
	}
	plan := prompt.Fragment{Role: model.MessageRoleUser, Kind: "plan", Source: "host", Text: "in progress"}
	_, w, err := (prompt.Window{}).Prepare(history[:1], []prompt.Fragment{plan})
	if err != nil {
		t.Fatal(err)
	}
	plan.Text = "all steps done"
	_, w, err = w.Prepare(history[:1], []prompt.Fragment{plan})
	if err != nil {
		t.Fatal(err)
	}
	_, w, err = w.PrepareInputs(history, nil, "", []prompt.InputSnapshot{{At: 2, Kinds: []string{"plan"}}})
	if err != nil {
		t.Fatal(err)
	}

	retained := slices.Clone(history)
	retained[0] = model.NewUserMessage("summary")
	retained[0].Metadata = &model.MessageMetadata{Kind: "handoff"}
	mapped, err := restored(t, w).Remap(retained, []int{0, 1, 2, 3, 4})
	if err != nil {
		t.Fatal(err)
	}
	saved := restored(t, mapped)
	request, err := saved.Prefix(retained)
	if err != nil || !saved.Matches(retained) {
		t.Fatal("failed to restore remapped window", err)
	}
	text := windowText(request)
	for _, want := range []string{"in progress", "summary", plan.Text, "finished", "no longer applies", "review", "continue"} {
		_, rest, ok := strings.Cut(text, want)
		if !ok {
			t.Fatalf("missing or misplaced %q in compacted history:\n%s", want, windowText(request))
		}
		text = rest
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
	runtimes := []string{core.Persistent, core.Swarm, core.Persistent, ""}
	var history []model.Message
	var w prompt.Window
	for i, mode := range modes {
		history = append(history, submission("input "+string(mode)))
		config := prompt.Config{Mode: mode, RuntimeMode: runtimes[i], Tools: []core.AgentTool{namedTool("read"), namedTool("clara__subagent__spawn")}}
		msg, next, err := w.Prepare(history, prompt.Policy(config))
		if err != nil {
			t.Fatal(err)
		}
		if strings.Count(windowText(msg), prompt.Default(core.Swarm)) != 1 {
			t.Fatal("Swarm policy missing or repeated after a runtime switch")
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
	if strings.Count(before, prompt.Default(core.Swarm)) != 1 || strings.Contains(after, prompt.Default(core.Swarm)) ||
		strings.Contains(before, prompt.Default(core.Persistent)) || strings.Count(after, prompt.Default(core.Persistent)) != 1 {
		t.Fatal("remapping lost the shared Swarm policy or restored Persistent at the wrong input")
	}
	if strings.Count(before, proactiveNotice) != 1 || strings.Count(after, proactiveNotice) != 1 ||
		strings.Index(after, proactiveNotice) > strings.Index(after, "input plan") {
		t.Fatal("remapping misplaced the Swarm or Persistent delegation notice")
	}
}

func TestSwarmReactivationReusesWorkflow(t *testing.T) {
	var history, previous []model.Message
	var w prompt.Window
	config := prompt.Config{Mode: prompt.Execute, Tools: []core.AgentTool{namedTool("clara__subagent__spawn")}}
	for i, runtime := range []string{core.Swarm, core.Swarm, "", core.Swarm} {
		activated := runtime == core.Swarm && config.RuntimeMode != core.Swarm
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
		if strings.Count(windowText(messages), prompt.Default(core.Swarm)) != 1 {
			t.Fatal("reactivation dropped or repeated the Swarm workflow")
		}
		previous, w = messages, restored(t, next)
	}
}

func TestWindowRestoresLargeJournalAndWithdrawsWithoutRepeatingBodies(t *testing.T) {
	history := []model.Message{submission("old")}
	f := prompt.Fragment{Kind: "workspace_instructions", Source: "host", Role: model.MessageRoleUser, Text: strings.Repeat("a", 4<<20)}
	_, w, err := (prompt.Window{}).Prepare(history, []prompt.Fragment{f})
	if err != nil {
		t.Fatal(err)
	}
	history = append(history, submission("changed"))
	f.Text = strings.Repeat("b", 4<<20)
	_, w, err = w.Prepare(history, []prompt.Fragment{f})
	if err != nil {
		t.Fatal(err)
	}
	w.Projection = &prompt.Projection{Route: "test"}
	w = restored(t, w)
	if len(w.Entries) != 2 || w.Snapshot[0].Text != f.Text || w.Projection == nil || w.Projection.Route != "test" {
		t.Fatal("large journal or projection did not round trip")
	}
	_, next, err := w.Prepare(append(history, submission("deleted")), nil)
	if err != nil || next.Entries[len(next.Entries)-1].Changes[0].Fragment.Text != "" {
		t.Fatal("withdrawal re-stored a large fragment", err)
	}
}

func TestWindowKeepsAllChangesAcrossLongSessions(t *testing.T) {
	history := []model.Message{submission("old")}
	_, w, err := (prompt.Window{}).Prepare(history, nil)
	if err != nil {
		t.Fatal(err)
	}
	f := prompt.Fragment{Kind: "skills", Source: "host", Role: model.MessageRoleUser, Text: "first"}
	w.Entries = make([]prompt.ContextEntry, 8192)
	for i := range w.Entries {
		w.Entries[i] = prompt.ContextEntry{Changes: []prompt.Change{{Fragment: f}}}
	}
	f.Text = "last"
	history = append(history, submission("new"))
	_, w, err = w.Prepare(history, []prompt.Fragment{f})
	if err != nil {
		t.Fatal(err)
	}
	w = restored(t, w)
	if len(w.Entries) != 8193 || w.Entries[0].Changes[0].Fragment.Text != "first" || w.Snapshot[0].Text != "last" {
		t.Fatal("lost context journal entries")
	}
}

func BenchmarkWindowModeSwitch(b *testing.B) {
	config := prompt.Config{Tools: []core.AgentTool{namedTool("read"), namedTool("clara__question__ask"), namedTool("edit")}}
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

func TestUpgradeToolGuidancePreservesUserContent(t *testing.T) {
	rule := prompt.Fragment{Role: model.MessageRoleUser, Kind: "workspace_instructions", Source: "AGENTS.md", Text: "Keep the old exec_command fixture."}
	old := []prompt.Fragment{
		{Role: model.MessageRoleDeveloper, Source: "host", Kind: "permissions_instructions", Text: "Invoke exec_command"},
		{Role: model.MessageRoleDeveloper, Source: "clara-cloud", Kind: "tool_workflow", Text: "Call write_stdin"},
		{Role: model.MessageRoleDeveloper, Source: "prompt", Kind: "tasks", Text: "Use spawn_agent"},
		{Role: model.MessageRoleDeveloper, Source: "prompt", Kind: "mode_workflow", Scope: "hashline", Text: "Anchored file edits"},
		{Role: model.MessageRoleDeveloper, Source: "prompt", Kind: "collaboration_mode", Lifecycle: "input", Text: "<collaboration_mode>\nCurrent mode: execute. Only the host changes modes. Follow the latest mode and its instructions.\nActive workflows: coding, hashline.\n</collaboration_mode>", Workflows: "coding, hashline"},
		{Role: model.MessageRoleDeveloper, Source: "clara-cloud", Kind: "memory_updates", Text: "Use read with anchored=true to inspect a relevant match."},
		rule,
	}
	history := []model.Message{model.NewUserMessage("Explain the old write_stdin command.")}
	_, oldWindow, err := (prompt.Window{}).Prepare(history, old)
	if err != nil {
		t.Fatal(err)
	}
	current := append(prompt.Policy(prompt.Config{Mode: prompt.Execute, Tools: []core.AgentTool{namedTool("read"), namedTool("edit")}}), rule)
	inputs := []prompt.InputSnapshot{{At: len(history), Fragments: old}}
	history = append(history, model.NewUserMessage("Continue"))
	messages, next, err := restored(t, oldWindow).PrepareInputs(history, current, "", inputs)
	if err != nil {
		t.Fatal(err)
	}
	body := windowText(messages)
	for _, obsolete := range []string{"Invoke exec_command", "Call write_stdin", "Use spawn_agent", "Anchored file edits", "hashline", "anchored=true"} {
		if strings.Contains(body, obsolete) {
			t.Errorf("obsolete developer instructions survived: %s", obsolete)
		}
	}
	for _, keep := range []string{rule.Text, "Explain the old write_stdin command.", "Continue", "Current mode: execute", "Batch non-overlapping"} {
		if strings.Count(body, keep) != 1 {
			t.Errorf("lost or repeated %q", keep)
		}
	}
	replayed, _, err := restored(t, next).Prepare(history, current)
	if err != nil || windowText(replayed) != body || old[4].Workflows != "coding, hashline" {
		t.Fatalf("upgrade changed a prior checkpoint or was not stable: %v", err)
	}
}

func TestAddingToolsPreservesToolFreeContext(t *testing.T) {
	role := prompt.Fragment{Role: model.MessageRoleDeveloper, Kind: "agent_role", Source: "host", Text: "Answer from context."}
	history := []model.Message{submission("Inspect the supplied evidence.")}
	first, w, err := (prompt.Window{}).Prepare(history, []prompt.Fragment{role})
	if err != nil {
		t.Fatal(err)
	}
	history = append(history, submission("Read the project file."))
	current := prompt.Policy(prompt.Config{Mode: prompt.Execute, Subagent: true, Tools: []core.AgentTool{namedTool("read")}})
	next, _, err := restored(t, w).Prepare(history, current)
	if err != nil || !strings.HasPrefix(windowText(next), windowText(first)) || !strings.Contains(windowText(next), "<codemode>") {
		t.Fatalf("enabling tools rewrote the direct-only step: %v", err)
	}
}

func TestToolCatalogUpgradeRetainsHistoryAndUserRules(t *testing.T) {
	rule := prompt.Fragment{Role: model.MessageRoleUser, Source: "AGENTS.md", Kind: "workspace_instructions", Text: "Document the tools.read_skill fixture."}
	old := []prompt.Fragment{
		{Role: model.MessageRoleDeveloper, Source: "prompt", Lifecycle: "window", Kind: "reply", Text: "Call reply with the object required by its schema."},
		{Role: model.MessageRoleDeveloper, Source: "prompt", Lifecycle: "window", Kind: "skills", Text: "Use tools.read_skill."},
		{Role: model.MessageRoleDeveloper, Source: "prompt", Lifecycle: "window", Kind: "mode_workflow", Scope: "questions", Text: "Use tools.request_user_input."},
		{Role: model.MessageRoleDeveloper, Source: "clara-cloud", Lifecycle: "window", Kind: "agent_role", Text: "Use tools.pdf_read."},
		{Role: model.MessageRoleDeveloper, Source: "prompt", Lifecycle: "input", Kind: "collaboration_mode", Text: "Current mode: plan."},
		rule,
	}
	history := []model.Message{
		submission("Inspect the archive."),
		{Role: model.MessageRoleAssistant, Content: []model.MessagePart{model.ToolCallPart{ToolCallID: "one", ToolName: "reply", Input: "{}"}}},
		{Role: model.MessageRoleTool, Content: []model.MessagePart{model.ToolResultPart{ToolCallID: "one", Output: model.ToolResultOutputContentText{Text: "ok"}}}},
	}
	_, previous, err := (prompt.Window{}).Prepare(history, old)
	if err != nil {
		t.Fatal(err)
	}
	previous.Version = 2
	inputs := []prompt.InputSnapshot{{At: len(history), Fragments: old}}
	current := append(prompt.Policy(prompt.Config{Mode: prompt.Execute, Tools: []core.AgentTool{namedTool("read")}}), rule)
	messages, next, err := restored(t, previous).PrepareInputs(history, current, "", inputs)
	if err != nil {
		t.Fatal(err)
	}
	text := windowText(messages)
	for _, obsolete := range []string{"Call reply", "Use tools.read_skill", "tools.request_user_input", "tools.pdf_read"} {
		if strings.Contains(text, obsolete) {
			t.Errorf("replayed removed guidance %q", obsolete)
		}
	}
	for _, keep := range []string{rule.Text, "Current mode: plan.", "Current mode: execute.", "SKILL.md"} {
		if !strings.Contains(text, keep) {
			t.Errorf("missing %q", keep)
		}
	}
	start := slices.IndexFunc(messages, func(m model.Message) bool { return reflect.DeepEqual(m, history[0]) })
	if start < 0 || len(messages)-start < len(history) || !reflect.DeepEqual(messages[start:start+len(history)], history) {
		t.Fatal("historical tool exchange changed")
	}
	again, _, err := restored(t, next).Prepare(history, current)
	if err != nil || !reflect.DeepEqual(messages, again) {
		t.Fatalf("tool catalog upgrade changed on replay: %v", err)
	}
}

func TestFoldNoticeProjectsOnlyHostGuidance(t *testing.T) {
	for _, notice := range []string{
		"Earlier exchanges were folded. Use message_search to retrieve their text when needed.",
		"Earlier messages were folded out of context. Use message_search with scope=current to retrieve original messages and their neighbours.",
	} {
		history := []model.Message{model.NewUserMessage(notice), submission(notice)}
		history[0].Metadata = &model.MessageMetadata{Kind: "handoff"}
		messages, window, err := (prompt.Window{}).Prepare(history, nil)
		if err != nil {
			t.Fatal(err)
		}
		prefix, err := window.Prefix(history)
		if err != nil || !reflect.DeepEqual(messages, prefix) || !window.Matches(history) {
			t.Fatal("inconsistent projection or changed transcript", err)
		}
		if !strings.Contains(windowText(messages[:1]), "clara__context__list") || !reflect.DeepEqual(messages[1], history[1]) ||
			strings.Count(windowText(history), notice) != 2 {
			t.Fatal("fold notice leaked into user text")
		}
	}
}

func TestShellGuidanceUpgradePreservesHistory(t *testing.T) {
	current := prompt.Policy(prompt.Config{Tools: []core.AgentTool{namedTool("shell")}})
	old := slices.Clone(current)
	for i := range old {
		if old[i].Kind == "codemode" || old[i].Kind == "commands" {
			old[i].Text = strings.ReplaceAll(old[i].Text, "shell", "bash")
		}
	}
	rule := prompt.Fragment{Role: model.MessageRoleUser, Source: "AGENTS.md", Kind: "workspace_instructions", Text: "Document the tools.bash example."}
	history := []model.Message{
		submission("What did bash print?"),
		{Role: model.MessageRoleAssistant, Content: []model.MessagePart{model.ToolCallPart{ToolCallID: "one", ToolName: "bash", Input: `{"command":"echo hello"}`}}},
		{Role: model.MessageRoleTool, Content: []model.MessagePart{model.ToolResultPart{ToolCallID: "one", Output: model.ToolResultOutputContentText{Text: "hello"}}}},
	}
	_, previous, err := (prompt.Window{}).Prepare(history, append(old, rule))
	if err != nil {
		t.Fatal(err)
	}
	queued := []prompt.InputSnapshot{{At: len(history), Fragments: old}}
	messages, next, err := restored(t, previous).PrepareInputs(history, append(current, rule), "", queued)
	if err != nil {
		t.Fatal(err)
	}
	text := windowText(messages)
	for _, want := range []string{rule.Text, "tools.shell returns", "Use shell for one-shot commands."} {
		if strings.Count(text, want) != 1 {
			t.Fatalf("missing or repeated %q: %s", want, text)
		}
	}
	if strings.Contains(text, "tools.bash returns") || strings.Contains(text, "Use bash for one-shot commands.") {
		t.Fatal("obsolete shell guidance survived")
	}
	start := slices.IndexFunc(messages, func(m model.Message) bool { return reflect.DeepEqual(m, history[0]) })
	if start < 0 || len(messages)-start < len(history) || !reflect.DeepEqual(messages[start:start+len(history)], history) {
		t.Fatal("historical user input, command or output changed")
	}
	again, _, err := restored(t, next).Prepare(history, append(current, rule))
	if err != nil || !reflect.DeepEqual(messages, again) {
		t.Fatalf("shell policy changed on replay: %v", err)
	}
}

func TestCompactPolicyReplacesGeneratedContextOnce(t *testing.T) {
	cfg := prompt.Config{Mode: prompt.Execute, Tools: []core.AgentTool{namedTool("read")}}
	const oldText = "<codemode>\nUse codemode to batch independent calls with Promise.allSettled, chain dependent calls and filter large results.\n</codemode>"
	rule := prompt.Fragment{Role: model.MessageRoleUser, Source: "AGENTS.md", Kind: "workspace_instructions", Lifecycle: "window", Text: oldText}
	custom := prompt.Fragment{Role: model.MessageRoleDeveloper, Source: "host", Kind: "custom", Lifecycle: "window", Text: "custom contract"}
	current := append(prompt.Policy(cfg), rule, custom)
	old := slices.Clone(current)
	old[0].Text = oldText
	old = append(old,
		prompt.Fragment{Role: model.MessageRoleDeveloper, Source: "clara-cloud", Kind: "tool_workflow", Lifecycle: "window", Text: "old workflow"},
		prompt.Fragment{Role: model.MessageRoleDeveloper, Source: "host", Scope: "current agent", Kind: "permissions_instructions", Lifecycle: "window", Text: "old permissions"},
	)
	history := []model.Message{submission("user record")}
	_, w, err := (prompt.Window{}).Prepare(history, old)
	if err != nil {
		t.Fatal(err)
	}
	history = append(history, submission("next request"))
	inputs := []prompt.InputSnapshot{{At: 1, Fragments: old}}
	first, next, err := restored(t, w).PrepareInputs(history, current, "short base", inputs)
	if err != nil {
		t.Fatal(err)
	}
	text := windowText(first)
	for _, want := range []string{oldText, "custom contract", "user record", "short base", "Use scripts for tools", "Current mode: execute."} {
		if strings.Count(text, want) != 1 {
			t.Fatalf("expected one %q in %s", want, text)
		}
	}
	if strings.Contains(text, "old workflow") || strings.Contains(text, "old permissions") || inputs[0].Fragments[0].Text != oldText {
		t.Fatal("obsolete host policy replayed or input mutated")
	}
	again, _, err := restored(t, next).PrepareWithBase(history, current, "short base")
	if err != nil || !reflect.DeepEqual(first, again) {
		t.Fatalf("migrated window was not stable: %v", err)
	}
}

func TestToolNamespaceRefreshAfterGrantChange(t *testing.T) {
	cfg := prompt.Config{Mode: prompt.Execute, Tools: []core.AgentTool{namedTool("clara__terminal__open"), namedTool("clara__subagent__spawn")}}
	const previous = "pi__"
	const userText = "user recorded " + previous + "example"
	rule := prompt.Fragment{Role: model.MessageRoleUser, Source: "AGENTS.md", Kind: "workspace_instructions", Lifecycle: "window", Text: "Custom rule\n- " + previous + "example"}
	old := prompt.Policy(cfg)
	legacy := strings.NewReplacer("clara__terminal", previous+"terminals__tools", "clara__subagent", previous+"subagents__tools")
	for i := range old {
		old[i].Text = legacy.Replace(old[i].Text)
	}
	history := []model.Message{submission(userText)}
	_, w, err := (prompt.Window{}).Prepare(history, append(old, rule))
	if err != nil {
		t.Fatal(err)
	}
	cfg.Tools = cfg.Tools[1:]
	current := append(prompt.Policy(cfg), rule)
	history = append(history, submission("next request"))
	inputs := []prompt.InputSnapshot{{At: 1, Fragments: old}}
	first, next, err := restored(t, w).PrepareInputs(history, current, "", inputs)
	if err != nil {
		t.Fatal(err)
	}
	text := windowText(first)
	if strings.Count(text, previous) != 2 || !strings.Contains(text, rule.Text) || !strings.Contains(text, userText) ||
		strings.Contains(text, "clara__terminal") || strings.Count(text, "tools.clara__subagent__spawn") != 1 {
		t.Fatalf("unexpected tool guidance after namespace refresh: %s", text)
	}
	again, _, err := restored(t, next).Prepare(history, current)
	if err != nil || !reflect.DeepEqual(first, again) {
		t.Fatalf("repeated tool guidance after reload: %v", err)
	}
}

func TestSwarmUpgradesSavedAndQueuedWorkflows(t *testing.T) {
	cfg := prompt.Config{Mode: prompt.Execute, RuntimeMode: core.Swarm, Tools: []core.AgentTool{namedTool("clara__subagent__spawn")}}
	current := prompt.Policy(cfg)
	old := slices.Clone(current)
	for i, f := range old {
		switch f.Kind {
		case "mode_workflow":
			old[i].Scope = "ultra"
			old[i].Text = "<mode_workflow name=\"ultra\">\n# Ultra\n\nUltra authorizes delegation.\n</mode_workflow>"
		case "collaboration_mode":
			old[i].Workflows = "ultra"
			old[i].Text = strings.NewReplacer("swarm", "ultra", "Swarm delegation", "Proactive delegation").Replace(f.Text)
		}
	}
	history := []model.Message{submission("keep the user's ultra example")}
	_, window, err := (prompt.Window{}).Prepare(history, old)
	if err != nil {
		t.Fatal(err)
	}
	queue := []prompt.InputSnapshot{{At: 1, Fragments: old}}
	history = append(history, submission("continue"))
	msg, next, err := restored(t, window).PrepareInputs(history, current, "", queue)
	if err != nil {
		t.Fatal(err)
	}
	body := windowText(msg)
	if strings.Count(body, "ultra") != 1 || !strings.Contains(body, "keep the user's ultra example") ||
		strings.Contains(body, "# Ultra") || strings.Count(body, "# Swarm") != 1 ||
		strings.Count(body, "Swarm delegation is active") != 1 || !strings.Contains(body, "start independent work in parallel immediately") {
		t.Fatalf("unexpected upgraded request %q", body)
	}
	again, _, err := restored(t, next).Prepare(history, current)
	if err != nil || !reflect.DeepEqual(again, msg) || queue[0].Fragments[len(old)-1].Workflows != "ultra" {
		t.Fatal("unstable upgrade or mutated queued inputs", err)
	}
}

func TestSwarmReplacesObsoleteChildEffortInSavedAndQueuedPrompts(t *testing.T) {
	const oldRule = "Leave reasoning unset. Each model runs at its highest supported effort."
	cfg := prompt.Config{Mode: prompt.Execute, RuntimeMode: core.Persistent, Tools: []core.AgentTool{namedTool("clara__subagent__spawn")}}
	current := prompt.Policy(cfg)
	old := slices.Clone(current)
	for i, f := range old {
		if f.Kind == "mode_workflow" && f.Scope == core.Swarm {
			old[i].Text = "<mode_workflow name=\"swarm\">\n# Swarm\n\n" + oldRule + "\n</mode_workflow>"
		}
	}
	history := []model.Message{submission("User quote: " + oldRule)}
	_, w, err := (prompt.Window{}).Prepare(history, old)
	if err != nil {
		t.Fatal(err)
	}
	queue := []prompt.InputSnapshot{{At: 1, Fragments: old}}
	history = append(history, submission("Continue"))
	request, next, err := restored(t, w).PrepareInputs(history, current, "", queue)
	if err != nil {
		t.Fatal(err)
	}
	body := windowText(request)
	if strings.Count(body, oldRule) != 1 || !strings.Contains(body, "User quote: "+oldRule) ||
		strings.Count(body, prompt.Default(core.Swarm)) != 1 || strings.Count(body, proactiveNotice) != 1 {
		t.Fatalf("unexpected swarm guidance: %s", body)
	}
	again, _, err := restored(t, next).Prepare(history, current)
	if err != nil || !reflect.DeepEqual(again, request) {
		t.Fatalf("unstable swarm upgrade: %v", err)
	}
}

func TestRetiredToolGroupsRefreshSavedAndQueuedGuidance(t *testing.T) {
	cfg := prompt.Config{Mode: prompt.Execute, Tools: []core.AgentTool{namedTool("read")}}
	rule := prompt.Fragment{Kind: "workspace_instructions", Source: "AGENTS.md", Lifecycle: "window", Role: model.MessageRoleUser, Text: "Keep my rules"}
	old := append(prompt.Policy(cfg), rule)
	history := []model.Message{submission("before")}
	_, window, err := (prompt.Window{}).Prepare(history, old)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := window.Marshal()
	if err != nil {
		t.Fatal(err)
	}
	legacy := bytes.Replace(raw, []byte("{"), []byte(`{"DisabledGroups":"terminal",`), 1)
	loaded, err := prompt.LoadWindow(legacy)
	if err != nil {
		t.Fatal(err)
	}
	cfg.Tools = append(cfg.Tools, namedTool("clara__terminal__open"))
	current := append(prompt.Policy(cfg), rule)
	queue := []prompt.InputSnapshot{{At: 1, Fragments: old}}
	history = append(history, submission("after"))
	first, next, err := loaded.PrepareInputs(history, current, "", queue)
	if err != nil {
		t.Fatal(err)
	}
	body := windowText(first)
	for _, want := range []string{"<codemode>", "- clara__terminal", "Current mode: execute.", rule.Text} {
		if strings.Count(body, want) != 1 {
			t.Fatalf("expected one %q in %s", want, body)
		}
	}
	saved, err := next.Marshal()
	if err != nil || bytes.Contains(saved, []byte("DisabledGroups")) {
		t.Fatalf("checkpoint retained tool preferences: %v", err)
	}
	replayed, _, err := restored(t, next).Prepare(history, current)
	if err != nil || !reflect.DeepEqual(first, replayed) || len(queue[0].Fragments) != len(old) {
		t.Fatalf("tool refresh was not stable or mutated queued input: %v", err)
	}
}
