package inspection_test

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"unicode/utf8"

	ent "clara/ent/cloud"
	"clara/internal/selected/agent/cloud/agenttest"
	"clara/internal/selected/agent/cloud/demo"
	"clara/internal/selected/agent/cloud/inspection"
	msgcontract "clara/internal/selected/channels/agent/contract"
	chats "clara/internal/selected/chat/cloud"
	"clara/internal/selected/chat/cloud/checkpoint"
	"clara/internal/selected/chat/cloud/composer"
	chatlog "clara/internal/selected/chat/cloud/history"
	"clara/internal/selected/chat/cloud/prompting"
	"clara/internal/selected/models/cloud"
	"clara/internal/selected/storage/cloud"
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
			s := agenttest.New(t)
			language := &agenttest.CapturedPromptModel{}
			s.Model = language
			c, err := s.Conversations.Create(ctx, "one", "\u68c0\u67e5\u4e0a\u4e0b\u6587", scenario.clara)
			if err != nil {
				t.Fatal(err)
			}
			if scenario.plan {
				if err := s.Conversations.SetPlanMode(ctx, "one", c.ID, true); err != nil {
					t.Fatal(err)
				}
			}
			agenttest.WriteTestMemory(t, s, "account-memory-marker")
			instructionScope := blob.Instructions
			if scenario.clara {
				instructionScope = blob.ResidentInstructions
			}
			rules := strings.Repeat("界", inspection.ContextDetailLimit/3+1) + "\nworkspace-rule-marker"
			if err := s.Blobs.Scope(instructionScope).Write(ctx, "one", "/AGENTS.md", []byte(rules), 0600, true, true); err != nil {
				t.Fatal(err)
			}
			initial, err := chatlog.WorkingContext(ctx, s.DB.Client, c.ID)
			if err != nil {
				t.Fatal(err)
			}
			preview, err := s.Inspection.Context(ctx, "one", c.ID, nil, nil, nil)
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
			if !inspectionHasPrompt(preview, checkpoint.MemoryFragmentKind, "account-memory-marker") {
				t.Fatal("runtime memory missing")
			}
			if !slices.ContainsFunc(preview.PromptSections, func(section inspection.ContextPromptSection) bool {
				return section.Kind == "workspace_instructions" && section.Text == rules &&
					section.Characters == int64(utf8.RuneCountInString(rules)) && !section.Truncated
			}) {
				t.Fatal("workspace instructions missing or truncated")
			}
			working, err := chatlog.WorkingContext(ctx, s.DB.Client, c.ID)
			if err != nil || working.Version != initial.Version || len(language.Calls) != 0 {
				t.Fatalf("inspection changed working context or called model: versions=%d/%d model calls=%d error=%v", initial.Version, working.Version, len(language.Calls), err)
			}
			if !slices.ContainsFunc(preview.Tools, func(item inspection.ContextTool) bool { return item.Name == "codemode" }) || slices.ContainsFunc(preview.Tools, func(item inspection.ContextTool) bool { return item.Name == msgcontract.SkipReplyToolName }) {
				t.Fatal("idle preview changed the resident tool catalog")
			}

			agenttest.SubmitTest(t, s, c.ID, "\u4f60\u597d", "steer")
			j := agenttest.NextJob(t, s, c.ID)
			if scenario.clara {
				language.Reply = func(ctx context.Context, call model.Call, step int) (model.StreamResponse, error) {
					if step == 1 {
						var err error
						preview, err = s.Inspection.Context(ctx, "one", c.ID, nil, nil, nil)
						if err != nil {
							return nil, err
						}
					}
					return language.Fixture.Stream(ctx, call)
				}
				err = s.Execution.Execute(ctx, j, s.Execution.StreamResident, s.Execution.CheckReply)
			} else {
				err = s.Execution.Run(ctx, j)
			}
			if err != nil || len(language.Calls) == 0 {
				t.Fatalf("run calls=%d: %v", len(language.Calls), err)
			}
			first := language.Calls[0]
			if agenttest.PromptTool(first, msgcontract.SkipReplyToolName) != scenario.clara {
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
			agenttest.RequirePromptText(t, agenttest.PromptLayerText(first, model.MessageRoleUser), "account-memory-marker", "workspace-rule-marker")
		})
	}
}

func TestContextInspectionKeepsRunningTaskSnapshot(t *testing.T) {
	ctx := t.Context()
	s := agenttest.New(t)
	chat := agenttest.OrdinaryTest(t, s)
	var running inspection.ContextInspection
	s.Model = &agenttest.CapturedPromptModel{Reply: func(ctx context.Context, call model.Call, step int) (model.StreamResponse, error) {
		switch step {
		case 1:
			return agenttest.CalendarFixtureCall("clara__subagent__spawn", `{"wait":true,"name":"inspect_child","role":"researcher","task":"Inspect the project"}`), nil
		case 2:
			return agenttest.ResidentTextStream("child result"), nil
		default:
			preview, err := s.Inspection.Context(ctx, "one", chat.ID, nil, nil, nil)
			running = preview
			return agenttest.ResidentTextStream("done"), err
		}
	}}
	agenttest.SubmitTest(t, s, chat.ID, "inspect", "steer")
	if err := s.Execution.Run(ctx, agenttest.NextJob(t, s, chat.ID)); err != nil {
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
	idle, err := s.Inspection.Context(ctx, "one", chat.ID, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if idle.Active || inspectionHasPrompt(idle, "tasks", "inspect_child") {
		t.Fatal("idle preview retained the previous run's child task")
	}
}

func TestInspectionShowsModeInjectionAtOriginalInput(t *testing.T) {
	ctx := t.Context()
	s := agenttest.New(t)
	chat := agenttest.OrdinaryTest(t, s)
	agenttest.SubmitTest(t, s, chat.ID, "first", "steer")
	if err := s.Execution.Run(ctx, agenttest.NextJob(t, s, chat.ID)); err != nil {
		t.Fatal(err)
	}
	first, err := s.Inspection.Context(ctx, "one", chat.ID, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Conversations.SetPlanMode(ctx, "one", chat.ID, true); err != nil {
		t.Fatal(err)
	}
	before := first.MessageCount + 1
	check := func() inspection.ContextInspection {
		t.Helper()
		preview, err := s.Inspection.Context(ctx, "one", chat.ID, nil, nil, nil)
		if err != nil {
			t.Fatal(err)
		}
		var notices []inspection.ContextPromptSection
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
	agenttest.SubmitTest(t, s, chat.ID, "second", "steer")
	if err := s.Execution.Run(ctx, agenttest.NextJob(t, s, chat.ID)); err != nil {
		t.Fatal(err)
	}
	if preview := check(); preview.Messages[before-1].Role != "user" || preview.LastPrefix == nil ||
		preview.LastPrefix.Reason != "append" || preview.LastPrefix.MatchingTokens == 0 {
		t.Fatalf("mode change displaced its user input or request prefix: %+v", preview.LastPrefix)
	}
}

type inspectionLimitModel struct{ demo.Fixture }

func (inspectionLimitModel) ModelLimits() (int64, int64, []string) { return 1000, 200, nil }

func TestContextInspectionCalibratesCompactionThreshold(t *testing.T) {
	language := &agenttest.PromptBudgetModel{Window: 128000}
	budget := prompting.ModelCompactor(language, nil)
	history := []model.Message{model.NewUserMessage("previous request")}
	var window prompt.Window
	window.Observe(history, nil, prompting.PromptRoute(language))
	window.RecordUsage(model.Usage{TotalTokens: budget.BlockingThreshold()})
	check := func(messages []model.Message, want bool) {
		t.Helper()
		var inspection inspection.ContextInspection
		if err := inspection.SetUsageEstimates(messages, nil, language, budget, window); err != nil {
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
	language := &agenttest.PromptBudgetModel{}
	budget := prompting.ModelCompactor(language, nil)
	var inspection inspection.ContextInspection
	if err := inspection.SetUsageEstimates(nil, nil, language, budget, prompt.Window{}); err != nil {
		t.Fatal(err)
	}
	if inspection.ContextWindow != prompt.DefaultContextWindow || inspection.CompactionThresholdTokens != budget.BlockingThreshold() {
		t.Fatalf("model without limits reported window %d and threshold %d", inspection.ContextWindow, inspection.CompactionThresholdTokens)
	}
}

type inspectionSelectedModel struct {
	demo.Fixture
	alias string
}

func (m inspectionSelectedModel) Model() string { return m.alias }

func TestModelPromptsFollowSelectionWithoutEnteringHistory(t *testing.T) {
	ctx := t.Context()
	s := agenttest.New(t)
	chat := agenttest.OrdinaryTest(t, s)
	models := agenttest.CaptureTaskModels(t, s,
		relay.Model{ID: "a", InternalEnabled: true, AllRequestsPrompt: "A-ALL", AgentPrompt: "A-AGENT"},
		relay.Model{ID: "b", InternalEnabled: true},
	)
	base := prompt.Base(prompt.Config{Identity: "Clara"})
	for _, alias := range []string{"a", "b", "a"} {
		choice := &composer.ModelSelection{Alias: alias}
		preview, err := s.Inspection.Context(ctx, "one", chat.ID, choice, nil, nil)
		if err != nil {
			t.Fatal(err)
		}
		want := base
		if alias == "a" {
			want = "A-ALL\n\n" + base + "\n\nA-AGENT"
		}
		if len(preview.PromptSections) == 0 || preview.PromptSections[0].Text != want {
			t.Fatalf("model %q preview has the wrong base", alias)
		}
		if _, err := s.Conversations.Submit(ctx, "one", chat.ID, chats.SubmitInput{Text: "Hello", Selection: choice}); err != nil {
			t.Fatal(err)
		}
		if err := s.Execution.Run(ctx, agenttest.NextJob(t, s, chat.ID)); err != nil {
			t.Fatal(err)
		}
		calls := models[alias].Calls
		if len(calls) == 0 {
			t.Fatalf("no call for model %q", alias)
		}
		call := calls[len(calls)-1]
		developer := agenttest.PromptLayerText(call, model.MessageRoleDeveloper)
		if !strings.HasPrefix(developer, want+"\n\n<agent_role>") {
			t.Fatalf("model %q request differs from its preview", alias)
		}
		request := agenttest.PromptHistoryJSON(t, call.Prompt)
		working, err := chatlog.WorkingContext(ctx, s.DB.Client, chat.ID)
		if err != nil {
			t.Fatal(err)
		}
		for _, marker := range []string{"A-ALL", "A-AGENT"} {
			if strings.Count(request, marker) != strings.Count(want, marker) ||
				strings.Contains(string(working.History), marker) || strings.Contains(string(working.PromptWindow), marker) {
				t.Fatalf("model %q repeated or persisted %q", alias, marker)
			}
		}
	}
}

func TestContextInspectionUsesComposerModelUntilRunIsQueued(t *testing.T) {
	ctx := t.Context()
	s := agenttest.New(t)
	s.SelectModel = func(_ context.Context, _ *ent.Tx, _ string, alias, _ string) (string, error) { return alias, nil }
	s.ResolveModel = func(_ context.Context, _, alias, _ string) (model.LanguageModel, error) {
		return inspectionSelectedModel{alias: alias}, nil
	}
	c, err := s.Conversations.Create(ctx, "one", "\u6a21\u578b\u8bbe\u7f6e", false)
	if err != nil {
		t.Fatal(err)
	}
	alias, effort := "configured", "low"
	if _, err := s.Conversations.SetPresentation(ctx, "one", c.ID, chats.Presentation{ModelAlias: &alias, Effort: &effort}); err != nil {
		t.Fatal(err)
	}
	selection := &composer.ModelSelection{Alias: "composer", Effort: "high"}
	preview, err := s.Inspection.Context(ctx, "one", c.ID, selection, nil, nil)
	if err != nil || preview.Active || preview.ModelAlias != selection.Alias || preview.ReasoningEffort != selection.Effort {
		t.Fatalf("idle context ignored the composer: model=%q effort=%q active=%t err=%v", preview.ModelAlias, preview.ReasoningEffort, preview.Active, err)
	}
	for _, mode := range []string{core.Swarm, core.Persistent} {
		choice := &composer.ModelSelection{Alias: "composer", Effort: "low", RuntimeMode: mode}
		preview, err = s.Inspection.Context(ctx, "one", c.ID, choice, nil, nil)
		if err != nil || preview.RuntimeMode != mode || preview.ReasoningEffort != "high" {
			t.Fatalf("expected effective %q reasoning, got mode=%q effort=%q err=%v", mode, preview.RuntimeMode, preview.ReasoningEffort, err)
		}
	}
	agenttest.SubmitTest(t, s, c.ID, "\u4f60\u597d", "steer")
	preview, err = s.Inspection.Context(ctx, "one", c.ID, selection, nil, nil)
	if err != nil || !preview.Active || preview.ModelAlias != alias || preview.ReasoningEffort != effort {
		t.Fatalf("queued context ignored the run settings: model=%q effort=%q active=%t err=%v", preview.ModelAlias, preview.ReasoningEffort, preview.Active, err)
	}
}

func TestContextInspectionAllowsUnavailableModelAndNeverCompacts(t *testing.T) {
	ctx := t.Context()
	s := agenttest.New(t)
	c, err := s.Conversations.Create(ctx, "one", "\u5148\u68c0\u67e5\u518d\u8fd0\u884c", false)
	if err != nil {
		t.Fatal(err)
	}
	s.Model = inspectionLimitModel{}
	preview, err := s.Inspection.Context(ctx, "one", c.ID, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !preview.WillCompact || preview.ContextWindow != 1000 || preview.OutputLimit != 200 || preview.CompactionThresholdTokens != 0 {
		t.Fatalf("bad resolved compaction threshold: %d / %d / %d over=%t", preview.ContextWindow, preview.OutputLimit, preview.CompactionThresholdTokens, preview.WillCompact)
	}
	s.SelectModel = func(_ context.Context, _ *ent.Tx, _ string, _, _ string) (string, error) { return "", relay.ErrModel }
	preview, err = s.Inspection.Context(ctx, "one", c.ID, &composer.ModelSelection{Alias: "removed"}, nil, nil)
	if err != nil || preview.ModelAlias != "" || len(preview.PromptSections) == 0 {
		t.Fatalf("removed model blocked inspection: model=%q prompts=%d error=%v", preview.ModelAlias, len(preview.PromptSections), err)
	}
}

func TestContextInspectionRespectsIsolatedWorkspaces(t *testing.T) {
	ctx := t.Context()
	s := agenttest.New(t)
	agenttest.WriteTestMemory(t, s, "shared-memory")
	if err := s.Blobs.Scope(blob.Instructions).Write(ctx, "one", "/AGENTS.md", []byte("shared-instructions"), 0600, false, true); err != nil {
		t.Fatal(err)
	}
	project := agenttest.TestProject(t, s, "isolated-preview")
	inside, err := s.Conversations.CreateInProject(ctx, "one", "\u9694\u79bb\u9879\u76ee", false, project.ID, "")
	if err != nil {
		t.Fatal(err)
	}
	temporary, err := s.Conversations.CreateTemporaryConversation(ctx, "one", "\u4e34\u65f6\u804a\u5929", "")
	if err != nil {
		t.Fatal(err)
	}
	for _, conversation := range []*ent.Conversation{inside, temporary} {
		snapshot, err := s.Inspection.Context(ctx, "one", conversation.ID, nil, nil, nil)
		if err != nil {
			t.Fatal(err)
		}
		hasMemory := inspectionHasPrompt(snapshot, checkpoint.MemoryFragmentKind, "shared-memory") || inspectionHasPrompt(snapshot, "account_memory", "")
		if conversation.ID == temporary.ID && (hasMemory || slices.ContainsFunc(snapshot.Tools, func(tool inspection.ContextTool) bool {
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
	s := agenttest.New(t)
	c, err := s.Conversations.Create(ctx, "one", "\u6d88\u606f\u65f6\u5e8f", false)
	if err != nil {
		t.Fatal(err)
	}
	encrypted := "secret-reasoning-state"
	binaryData := "secret-media-payload"
	long := strings.Repeat("\u6d88\u606f", inspection.ContextDetailLimit)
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
		working, err := chatlog.WorkingContext(ctx, tx.Client(), c.ID)
		if err != nil {
			return err
		}
		return chatlog.ReplaceAgentHistory(ctx, tx, c.ID, working.Version, history)
	}); err != nil {
		t.Fatal(err)
	}
	preview, err := s.Inspection.Context(ctx, "one", c.ID, nil, nil, nil)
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

func inspectionHasPrompt(preview inspection.ContextInspection, kind, text string) bool {
	return slices.ContainsFunc(preview.PromptSections, func(item inspection.ContextPromptSection) bool {
		return item.Kind == kind && strings.Contains(item.Text, text)
	})
}
