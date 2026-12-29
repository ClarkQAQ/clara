package agent

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"unicode/utf8"

	ent "clara/ent/cloud"
	"clara/internal/blob"
	"clara/internal/relay"
	"clara/pkg/core"
	"clara/pkg/core/prompt"
	"clara/pkg/model"
)

func TestContextInspectionMatchesConversationTools(t *testing.T) {
	for _, scenario := range []struct {
		name  string
		plan  bool
		clara bool
	}{
		{name: "execute"},
		{name: "plan", plan: true},
		{name: "clara", clara: true},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			ctx := t.Context()
			s := testService(t)
			language := &capturedPromptModel{}
			s.Model = language
			c, err := s.Create(ctx, "one", "\u68c0\u67e5\u4e0a\u4e0b\u6587", scenario.clara)
			if err != nil {
				t.Fatal(err)
			}
			if scenario.plan {
				if err := s.SetPlanMode(ctx, "one", c.ID, true); err != nil {
					t.Fatal(err)
				}
			}
			writeTestMemory(t, s, "account-memory-marker")
			instructionScope := blob.Instructions
			if scenario.clara {
				instructionScope = blob.ResidentInstructions
			}
			rules := strings.Repeat("界", contextDetailLimit/3+1) + "\nworkspace-rule-marker"
			if err := s.Blobs.Scope(instructionScope).Write(ctx, "one", "/AGENTS.md", []byte(rules), 0600, true, true); err != nil {
				t.Fatal(err)
			}
			initial, err := workingContext(ctx, s.DB.Client, c.ID)
			if err != nil {
				t.Fatal(err)
			}
			preview, err := s.InspectContext(ctx, "one", c.ID, nil, nil, nil)
			if err != nil {
				t.Fatal(err)
			}
			mode := "execute"
			if scenario.plan {
				mode = "plan"
			}
			if preview.Mode != mode || preview.Active || preview.ModelAlias != "demo" || preview.MessageCount != 0 || preview.InputTokens <= preview.ToolTokens {
				t.Fatalf("unexpected initial context: mode=%q model=%q active=%t messages=%d tokens=%d", preview.Mode, preview.ModelAlias, preview.Active, preview.MessageCount, preview.InputTokens)
			}
			if preview.InputTokens != preview.PromptTokens+preview.HistoryTokens+preview.ToolTokens {
				t.Fatalf("input estimate does not match its split: total=%d prompt=%d history=%d tools=%d", preview.InputTokens, preview.PromptTokens, preview.HistoryTokens, preview.ToolTokens)
			}
			if len(preview.PromptSections) == 0 || preview.PromptSections[0].Kind != "base" ||
				preview.PromptSections[0].Role != string(model.MessageRoleDeveloper) {
				t.Fatal("inspection lost the leading developer base")
			}
			if !inspectionHasPrompt(preview, memoryFragmentKind, "account-memory-marker") {
				t.Fatal("runtime memory missing")
			}
			if !slices.ContainsFunc(preview.PromptSections, func(section ContextPromptSection) bool {
				return section.Kind == "workspace_instructions" && section.Text == rules &&
					section.Characters == int64(utf8.RuneCountInString(rules)) && !section.Truncated
			}) {
				t.Fatal("workspace instructions missing or truncated")
			}
			working, err := workingContext(ctx, s.DB.Client, c.ID)
			if err != nil || working.Version != initial.Version || len(language.calls) != 0 {
				t.Fatalf("inspection changed working context or called model: versions=%d/%d model calls=%d error=%v", initial.Version, working.Version, len(language.calls), err)
			}
			if !slices.ContainsFunc(preview.Tools, func(item ContextTool) bool { return item.Name == "codemode" }) || slices.ContainsFunc(preview.Tools, func(item ContextTool) bool { return item.Name == skipReplyToolName }) {
				t.Fatal("idle preview changed the resident tool catalog")
			}

			submitTest(t, s, c.ID, "\u4f60\u597d", "steer")
			j := nextJob(t, s, c.ID)
			if scenario.clara {
				language.reply = func(ctx context.Context, call model.Call, step int) (model.StreamResponse, error) {
					if step == 1 {
						var err error
						preview, err = s.InspectContext(ctx, "one", c.ID, nil, nil, nil)
						if err != nil {
							return nil, err
						}
					}
					return language.Demo.Stream(ctx, call)
				}
				err = s.execute(ctx, j, s.Clara.stream, s.Clara.checkReply)
			} else {
				err = s.run(ctx, j)
			}
			if err != nil || len(language.calls) == 0 {
				t.Fatalf("run calls=%d: %v", len(language.calls), err)
			}
			first := language.calls[0]
			if promptTool(first, skipReplyToolName) != scenario.clara {
				t.Error("resident script catalog changed")
			}
			if len(first.Tools) != len(preview.Tools) {
				t.Fatalf("preview tools=%d model tools=%d", len(preview.Tools), len(first.Tools))
			}
			for i, item := range preview.Tools {
				if item.Name != first.Tools[i].GetName() {
					t.Errorf("tool %d: preview=%q model=%q", i, item.Name, first.Tools[i].GetName())
				}
			}
			requirePromptText(t, promptLayerText(first, model.MessageRoleUser), "account-memory-marker", "workspace-rule-marker")
		})
	}
}

func TestContextInspectionKeepsRunningTaskSnapshot(t *testing.T) {
	ctx := t.Context()
	s := testService(t)
	chat := ordinaryTest(t, s)
	var running ContextInspection
	s.Model = &capturedPromptModel{reply: func(ctx context.Context, call model.Call, step int) (model.StreamResponse, error) {
		switch step {
		case 1:
			return calendarFixtureCall("subagent_task", `{"task_name":"inspect_child","role":"researcher","message":"Inspect the project"}`), nil
		case 2:
			return residentTextStream("child result"), nil
		default:
			preview, err := s.InspectContext(ctx, "one", chat.ID, nil, nil, nil)
			running = preview
			return residentTextStream("done"), err
		}
	}}
	submitTest(t, s, chat.ID, "inspect", "steer")
	if err := s.run(ctx, nextJob(t, s, chat.ID)); err != nil {
		t.Fatal(err)
	}
	if !running.Active || !inspectionHasPrompt(running, "tasks", "inspect_child") {
		t.Fatal("running preview lost the checkpointed child task")
	}
	for _, section := range running.Injections {
		if section.Kind == "tasks" && section.Operation == "remove" {
			t.Fatal("running preview invented a task removal")
		}
	}
	idle, err := s.InspectContext(ctx, "one", chat.ID, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if idle.Active || inspectionHasPrompt(idle, "tasks", "inspect_child") {
		t.Fatal("idle preview retained the previous run's child task")
	}
}

func TestInspectionShowsModeInjectionAtOriginalInput(t *testing.T) {
	ctx := t.Context()
	s := testService(t)
	chat := ordinaryTest(t, s)
	submitTest(t, s, chat.ID, "first", "steer")
	if err := s.run(ctx, nextJob(t, s, chat.ID)); err != nil {
		t.Fatal(err)
	}
	first, err := s.InspectContext(ctx, "one", chat.ID, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.SetPlanMode(ctx, "one", chat.ID, true); err != nil {
		t.Fatal(err)
	}
	before := first.MessageCount + 1
	check := func() ContextInspection {
		t.Helper()
		preview, err := s.InspectContext(ctx, "one", chat.ID, nil, nil, nil)
		if err != nil {
			t.Fatal(err)
		}
		var notices []ContextPromptSection
		for _, section := range preview.Injections {
			if section.Kind == "collaboration_mode" {
				notices = append(notices, section)
			}
		}
		if len(notices) != 2 || notices[0].Before != 1 || notices[0].Operation != "add" ||
			notices[1].Before != before || notices[1].Operation != "replace" || notices[1].Group != "mode" ||
			!strings.Contains(notices[1].Text, "Current mode: plan") {
			t.Fatalf("wrong mode anchors: %+v", notices)
		}
		if !inspectionHasPrompt(preview, "collaboration_mode", "Current mode: plan") || inspectionHasPrompt(preview, "collaboration_mode", "Current mode: execute") {
			t.Fatal("active prompt includes an obsolete mode")
		}
		return preview
	}
	if preview := check(); preview.MessageCount != first.MessageCount || preview.Version != first.Version ||
		preview.LastPrefix == nil || first.LastPrefix == nil || *preview.LastPrefix != *first.LastPrefix {
		t.Fatal("preview of a pending change altered the transcript")
	}
	submitTest(t, s, chat.ID, "second", "steer")
	if err := s.run(ctx, nextJob(t, s, chat.ID)); err != nil {
		t.Fatal(err)
	}
	if preview := check(); preview.Messages[before-1].Role != "user" || preview.LastPrefix == nil ||
		preview.LastPrefix.Reason != "append" || preview.LastPrefix.MatchingTokens == 0 {
		t.Fatalf("mode change displaced its user input or request prefix: %+v", preview.LastPrefix)
	}
}

type inspectionLimitModel struct{ Demo }

func (inspectionLimitModel) ModelLimits() (int64, int64, []string) { return 1000, 200, nil }

func TestContextInspectionCalibratesCompactionThreshold(t *testing.T) {
	language := &promptBudgetModel{window: 128000}
	budget := modelCompactor(language, nil)
	history := []model.Message{model.NewUserMessage("previous request")}
	var window prompt.Window
	window.Observe(history, nil, promptRoute(language))
	window.RecordUsage(model.Usage{TotalTokens: budget.BlockingThreshold()})
	check := func(messages []model.Message, want bool) {
		t.Helper()
		var inspection ContextInspection
		if err := inspection.setUsageEstimates(messages, nil, language, budget, window); err != nil {
			t.Fatal(err)
		}
		if inspection.WillCompact != want {
			t.Fatalf("WillCompact = %t, want %t", inspection.WillCompact, want)
		}
	}
	check(history, false)
	check(append(history, model.NewUserMessage("new request")), true)
	check([]model.Message{model.NewUserMessage("changed prefix")}, false)
}

func TestContextInspectionUsesFallbackWindow(t *testing.T) {
	language := &promptBudgetModel{}
	budget := modelCompactor(language, nil)
	var inspection ContextInspection
	if err := inspection.setUsageEstimates(nil, nil, language, budget, prompt.Window{}); err != nil {
		t.Fatal(err)
	}
	if inspection.ContextWindow != prompt.DefaultContextWindow || inspection.CompactionThresholdTokens != budget.BlockingThreshold() {
		t.Fatalf("model without limits reported window %d and threshold %d", inspection.ContextWindow, inspection.CompactionThresholdTokens)
	}
}

type inspectionSelectedModel struct {
	Demo
	alias string
}

func (m inspectionSelectedModel) Model() string { return m.alias }

func TestContextInspectionUsesComposerModelUntilRunIsQueued(t *testing.T) {
	ctx := t.Context()
	s := testService(t)
	s.SelectModel = func(_ context.Context, _ *ent.Tx, _ string, alias, _ string) (string, error) { return alias, nil }
	s.ResolveModel = func(_ context.Context, _, alias, _ string) (model.LanguageModel, error) {
		return inspectionSelectedModel{alias: alias}, nil
	}
	c, err := s.Create(ctx, "one", "\u6a21\u578b\u8bbe\u7f6e", false)
	if err != nil {
		t.Fatal(err)
	}
	alias, effort := "configured", "low"
	if _, err := s.SetPresentation(ctx, "one", c.ID, Presentation{ModelAlias: &alias, Effort: &effort}); err != nil {
		t.Fatal(err)
	}
	composer := &ModelSelection{Alias: "composer", Effort: "high"}
	preview, err := s.InspectContext(ctx, "one", c.ID, composer, nil, nil)
	if err != nil || preview.Active || preview.ModelAlias != composer.Alias || preview.ReasoningEffort != composer.Effort {
		t.Fatalf("idle context ignored the composer: model=%q effort=%q active=%t err=%v", preview.ModelAlias, preview.ReasoningEffort, preview.Active, err)
	}
	for _, mode := range []string{core.Swarm, core.Persistent} {
		choice := &ModelSelection{Alias: "composer", Effort: "low", RuntimeMode: mode}
		preview, err = s.InspectContext(ctx, "one", c.ID, choice, nil, nil)
		if err != nil || preview.RuntimeMode != mode || preview.ReasoningEffort != "high" {
			t.Fatalf("expected effective %q reasoning, got mode=%q effort=%q err=%v", mode, preview.RuntimeMode, preview.ReasoningEffort, err)
		}
	}
	submitTest(t, s, c.ID, "\u4f60\u597d", "steer")
	preview, err = s.InspectContext(ctx, "one", c.ID, composer, nil, nil)
	if err != nil || !preview.Active || preview.ModelAlias != alias || preview.ReasoningEffort != effort {
		t.Fatalf("queued context ignored the run settings: model=%q effort=%q active=%t err=%v", preview.ModelAlias, preview.ReasoningEffort, preview.Active, err)
	}
}

func TestContextInspectionAllowsUnavailableModelAndNeverCompacts(t *testing.T) {
	ctx := t.Context()
	s := testService(t)
	c, err := s.Create(ctx, "one", "\u5148\u68c0\u67e5\u518d\u8fd0\u884c", false)
	if err != nil {
		t.Fatal(err)
	}
	s.Model = inspectionLimitModel{}
	preview, err := s.InspectContext(ctx, "one", c.ID, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !preview.WillCompact || preview.ContextWindow != 1000 || preview.OutputLimit != 200 || preview.CompactionThresholdTokens != 0 {
		t.Fatalf("bad resolved compaction threshold: %d / %d / %d over=%t", preview.ContextWindow, preview.OutputLimit, preview.CompactionThresholdTokens, preview.WillCompact)
	}
	s.SelectModel = func(_ context.Context, _ *ent.Tx, _ string, _, _ string) (string, error) { return "", relay.ErrModel }
	preview, err = s.InspectContext(ctx, "one", c.ID, &ModelSelection{Alias: "removed"}, nil, nil)
	if err != nil || preview.ModelAlias != "" || len(preview.PromptSections) == 0 {
		t.Fatalf("removed model blocked inspection: model=%q prompts=%d error=%v", preview.ModelAlias, len(preview.PromptSections), err)
	}
}

func TestContextInspectionRespectsIsolatedWorkspaces(t *testing.T) {
	ctx := t.Context()
	s := testService(t)
	writeTestMemory(t, s, "shared-memory")
	if err := s.Blobs.Scope(blob.Instructions).Write(ctx, "one", "/AGENTS.md", []byte("shared-instructions"), 0600, false, true); err != nil {
		t.Fatal(err)
	}
	project := testProject(t, s, "isolated-preview")
	inside, err := s.CreateInProject(ctx, "one", "\u9694\u79bb\u9879\u76ee", false, project.ID, "")
	if err != nil {
		t.Fatal(err)
	}
	temporary, err := s.CreateTemporaryConversation(ctx, "one", "\u4e34\u65f6\u804a\u5929", "")
	if err != nil {
		t.Fatal(err)
	}
	for _, conversation := range []*ent.Conversation{inside, temporary} {
		snapshot, err := s.InspectContext(ctx, "one", conversation.ID, nil, nil, nil)
		if err != nil {
			t.Fatal(err)
		}
		hasMemory := inspectionHasPrompt(snapshot, memoryFragmentKind, "shared-memory") || inspectionHasPrompt(snapshot, "account_memory", "")
		if conversation.ID == temporary.ID && (hasMemory || slices.ContainsFunc(snapshot.Tools, func(tool ContextTool) bool {
			return tool.Name == "memory_search" || tool.Name == "memory_index"
		})) {
			t.Fatalf("shared memory exposed in %s", conversation.Title)
		}
		projectPrompt := inspectionHasPrompt(snapshot, "workspace_instructions", "project-instruction-fixture")
		sharedPrompt := inspectionHasPrompt(snapshot, "workspace_instructions", "shared-instructions")
		if projectPrompt != (conversation.ID == inside.ID) || !sharedPrompt {
			t.Fatalf("wrong workspace instructions in %s: project=%t shared=%t", conversation.Title, projectPrompt, sharedPrompt)
		}
	}
	if files, err := s.Blobs.List(ctx, "one", "/project-"+project.ID); err != nil || len(files) != 1 || files[0].Path != "/project-"+project.ID+"/AGENTS.md" {
		t.Fatalf("preview changed project workspace: %+v, %v", files, err)
	}
}

func TestContextInspectionProjectsWorkHistory(t *testing.T) {
	ctx := t.Context()
	s := testService(t)
	c, err := s.Create(ctx, "one", "\u6d88\u606f\u65f6\u5e8f", false)
	if err != nil {
		t.Fatal(err)
	}
	encrypted := "secret-reasoning-state"
	binaryData := "secret-media-payload"
	long := strings.Repeat("\u6d88\u606f", contextDetailLimit)
	history := []model.Message{
		model.NewUserMessage("Prior conversation handoff:\n\u538b\u7f29\u6458\u8981"),
		{Role: model.MessageRoleAssistant, Content: []model.MessagePart{
			model.ReasoningPart{Text: "\u53ef\u89c1\u601d\u8003" + long, ItemID: "hidden-provider-id", Encrypted: &encrypted},
			model.TextPart{Text: "\u56de\u7b54"},
			model.ReasoningPart{Encrypted: &encrypted},
			model.FilePart{Filename: "\u7167\u7247.png", MediaType: "image/png", Data: []byte(binaryData)},
			model.ToolCallPart{ToolName: "exec_command", ToolCallID: "call-1", Input: `{"cmd":"exit 1"}`},
		}},
		{Role: model.MessageRoleTool, Content: []model.MessagePart{
			model.ToolResultPart{ToolCallID: "call-1", Output: model.ToolResultOutputContentText{Text: "Exit 1\n" + long}},
		}},
	}
	if err := s.DB.Write(ctx, func(tx *ent.Tx) error {
		working, err := workingContext(ctx, tx.Client(), c.ID)
		if err != nil {
			return err
		}
		return replaceAgentHistory(ctx, tx, c.ID, working.Version, history)
	}); err != nil {
		t.Fatal(err)
	}
	preview, err := s.InspectContext(ctx, "one", c.ID, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !preview.HasHandoff || !preview.Truncated || len(preview.Messages) != 3 || preview.Messages[0].Kind != "handoff" {
		t.Fatalf("unexpected timeline: count=%d handoff=%t truncated=%t", len(preview.Messages), preview.HasHandoff, preview.Truncated)
	}
	assistant := preview.Messages[1]
	got := assistant.Parts
	if len(got) != 4 || got[0].Kind != "reasoning" || !strings.HasPrefix(got[0].Text, "\u53ef\u89c1\u601d\u8003") || !got[0].Truncated ||
		got[1].Text != "\u56de\u7b54" || got[2].MediaType != "image/png" || got[3].ToolName != "exec_command" || got[3].Text != `{"cmd":"exit 1"}` {
		t.Fatal("assistant parts lost their order, text, or tool call details")
	}
	result := preview.Messages[2].Parts[0]
	if result.ToolName != "exec_command" || result.Status != "failed" || !result.Truncated || !utf8.ValidString(result.Text) {
		t.Fatalf("invalid tool result: name=%q status=%q size=%d", result.ToolName, result.Status, len(result.Text))
	}
	encoded, err := json.Marshal(preview)
	if err != nil {
		t.Fatal(err)
	}
	for _, private := range []string{encrypted, binaryData, "hidden-provider-id"} {
		if strings.Contains(string(encoded), private) {
			t.Errorf("provider or media data leaked: %q", private)
		}
	}
}

func inspectionHasPrompt(preview ContextInspection, kind, text string) bool {
	return slices.ContainsFunc(preview.PromptSections, func(item ContextPromptSection) bool {
		return item.Kind == kind && strings.Contains(item.Text, text)
	})
}
