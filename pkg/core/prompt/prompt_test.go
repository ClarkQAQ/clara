package prompt_test

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"clara/pkg/core"
	"clara/pkg/core/prompt"
	"clara/pkg/model"
)

func TestWithModelInstructions(t *testing.T) {
	for _, tc := range []struct{ base, all, agent, want string }{
		{"  base\n", "", " \n", "  base\n"},
		{"base", "all", "", "all\n\nbase"},
		{"base", "\t", "agent", "base\n\nagent"},
		{"", "all", "agent", "all\n\nagent"},
		{"base", " all\nsecond", "agent\t", " all\nsecond\n\nbase\n\nagent\t"},
	} {
		if got := prompt.WithModelInstructions(tc.base, tc.all, tc.agent); got != tc.want {
			t.Errorf("developer prefix %q, want %q", got, tc.want)
		}
	}
}

func TestSystemSelectsOnlyAvailableCapabilities(t *testing.T) {
	const ask = "clara__question__ask"
	const instructions = "AGENTS.md"
	const skill = "SKILL.md"
	const codeMode = "codemode"
	const checklist = "clara__plan__update"
	items := []core.AgentTool{
		namedTool(ask), namedTool("shell"),
		namedTool(checklist), namedTool("clara__subagent__spawn"),
		namedTool("read"), namedTool("edit"),
	}
	minimal := prompt.System(prompt.Config{Mode: prompt.Plan})
	for _, name := range []string{ask, instructions, skill, "shell", codeMode, checklist} {
		if strings.Contains(minimal, name) {
			t.Errorf("minimal prompt references %q", name)
		}
	}
	plan := prompt.System(prompt.Config{Mode: prompt.Plan, Tools: items})
	for _, name := range []string{ask, instructions, skill, "shell", codeMode, "# Command workflow", "# Delegation", "Current mode: plan", "SSH", "SFTP"} {
		if !strings.Contains(plan, name) {
			t.Errorf("Plan Mode omitted %q", name)
		}
	}
	for _, text := range []string{checklist, "# File edits", "# Coding workflow"} {
		if strings.Contains(plan, text) {
			t.Errorf("Plan Mode enables %q", text)
		}
	}
	for _, child := range []bool{false, true} {
		disabled := prompt.System(prompt.Config{Mode: prompt.Plan, Subagent: child, Tools: items, Parameters: &prompt.Parameters{OmitSSH: true}})
		if strings.Contains(disabled, "SSH") || strings.Contains(disabled, "SFTP") || !strings.Contains(disabled, "# Plan Mode") {
			t.Errorf("unexpected Plan Mode guidance without SSH, child=%v", child)
		}
	}
	execute := prompt.System(prompt.Config{Mode: prompt.Execute, Tools: items, Overrides: map[string]string{"coding": "Custom workflow."}})
	for _, text := range []string{codeMode, checklist, "# File edits", "# Delegation", "Custom workflow."} {
		if !strings.Contains(execute, text) {
			t.Errorf("execution prompt omitted %q", text)
		}
	}
	if strings.Contains(execute, "# Coding workflow") {
		t.Error("override did not replace the default fragment")
	}
}

func TestPlanProposalInstructions(t *testing.T) {
	config := prompt.Config{
		Mode: prompt.Plan, RuntimeMode: core.Persistent,
		Tools: []core.AgentTool{namedTool("clara__question__ask"), namedTool("clara__plan__update")},
	}
	plan := prompt.System(config)
	if strings.Count(plan, "\n<proposed_plan>\n# ") != 1 || strings.Count(plan, "\n</proposed_plan>\n") != 1 {
		t.Fatal("expected one proposal example with standalone tags and a Markdown title")
	}
	for _, text := range []string{"# Planning\n", "clara__plan__update", "# Execution checklist"} {
		if strings.Contains(plan, text) {
			t.Errorf("planning prompt contains execution guidance %q", text)
		}
	}
	config.Subagent = true
	if strings.Contains(prompt.System(config), "<proposed_plan>") {
		t.Error("child received proposal instructions")
	}
	config.Subagent, config.Mode = false, prompt.Execute
	execute := prompt.System(config)
	if strings.Contains(execute, "<proposed_plan>") || !strings.Contains(execute, "# Execution checklist") || !strings.Contains(execute, "plan[].status") {
		t.Error("expected only checklist instructions during execution")
	}
	config.Approved = true
	approved := prompt.System(config)
	for _, field := range []string{"plan[].status", "outcome", "summary"} {
		if !strings.Contains(approved, field) {
			t.Errorf("approved plan instructions omitted %q", field)
		}
	}
}

const proactiveNotice = "Swarm delegation is active"

func TestRuntimeWorkflows(t *testing.T) {
	for _, tc := range []struct {
		config prompt.Config
		want   string
	}{
		{prompt.Config{Mode: prompt.Execute}, ""},
		{prompt.Config{Mode: prompt.Execute, RuntimeMode: core.Swarm}, "swarm"},
		{prompt.Config{Mode: prompt.Execute, RuntimeMode: core.Persistent}, "swarm, persistent"},
		{prompt.Config{Mode: prompt.Plan, RuntimeMode: core.Persistent}, "swarm, persistent, exploration, plan"},
		{prompt.Config{Mode: prompt.Execute, RuntimeMode: core.Persistent, Subagent: true}, ""},
		{prompt.Config{Mode: prompt.Plan, RuntimeMode: core.Persistent, Subagent: true}, "exploration, plan_child"},
		{prompt.Config{Mode: prompt.Execute, RuntimeMode: core.Persistent, Role: "reviewer"}, ""},
	} {
		tc.config.Tools = []core.AgentTool{namedTool("clara__subagent__spawn")}
		fragments := prompt.Policy(tc.config)
		var names []string
		for _, f := range fragments {
			if f.Kind == "mode_workflow" {
				names = append(names, f.Scope)
			}
		}
		notice := fragments[len(fragments)-1]
		active := notice.Workflows
		if got := strings.Join(names, ", "); got != tc.want || active != tc.want {
			t.Errorf("%+v: loaded %q, active %q, want %q", tc.config, got, active, tc.want)
		}
		if strings.Contains(notice.Text, proactiveNotice) != strings.Contains(tc.want, core.Swarm) {
			t.Errorf("unexpected delegation policy in %q", notice.Text)
		}
		if strings.Contains(tc.want, core.Swarm) && !strings.Contains(prompt.System(tc.config), "Choose `reasoning` for each child") {
			t.Errorf("missing per-assignment reasoning guidance in %s", tc.want)
		}
	}
}

func TestSwarmNoticeRequiresBuiltInPolicyAndSpawnAgent(t *testing.T) {
	config := prompt.Config{Mode: prompt.Execute, RuntimeMode: core.Swarm}
	if strings.Contains(prompt.System(config), proactiveNotice) {
		t.Fatal("unexpected delegation notice without task tools")
	}
	config.Tools = []core.AgentTool{namedTool("subagent_task")}
	if strings.Contains(prompt.System(config), proactiveNotice) {
		t.Fatal("advertised parallel delegation with only a blocking task tool")
	}
	config.Tools = []core.AgentTool{namedTool("clara__subagent__spawn")}
	config.Overrides = map[string]string{core.Swarm: "Custom workflow."}
	if text := prompt.System(config); !strings.Contains(text, "Custom workflow.") || strings.Contains(text, proactiveNotice) {
		t.Fatal("built-in delegation notice leaked into the custom workflow")
	}
}

func TestPrepareUsesFirstDeveloperAndPreservesCallerMessages(t *testing.T) {
	ctx := t.Context()
	var request model.Call
	m := summaryModel{input: &request, response: &model.Response{Content: model.ResponseContent{model.TextContent{Text: "done"}}, FinishReason: model.FinishReasonStop}}
	const defaultSystem = "default system instructions"
	engine := core.NewAgent(m, core.WithSystemPrompt(defaultSystem))
	prepare := prompt.Prepare(prompt.Config{Mode: prompt.Plan, Overrides: map[string]string{"base": "SDK base"}}, func(context.Context) (prompt.Context, error) {
		return prompt.Context{Workspace: "/work", Rules: "account rules"}, nil
	})
	history := []model.Message{model.NewSystemMessage("retained caller system"), submission("first task"), model.NewDeveloperMessage("retained caller developer"), submission("next task")}
	_, err := engine.Generate(ctx, core.AgentCall{Messages: history, PrepareStep: prepare})
	if err != nil {
		t.Fatal(err)
	}
	first := request.Prompt[0]
	if first.Role != model.MessageRoleDeveloper || len(first.Content) != 1 || !strings.HasPrefix(windowText(request.Prompt[:1]), "SDK base\n\n") || !strings.Contains(windowText(request.Prompt[:1]), "# Plan Mode") {
		t.Fatal("SDK base and plan policy did not share the leading developer message")
	}
	if request.Prompt[1].Role != model.MessageRoleUser || !strings.Contains(windowText(request.Prompt[1:2]), "account rules") {
		t.Fatal("account rules lost their user role")
	}
	if text := windowText(request.Prompt); strings.Count(text, defaultSystem) != 1 || !strings.HasSuffix(text, windowText(history)) || windowText(history) != "retained caller system\nfirst task\nretained caller developer\nnext task\n" {
		t.Fatal("prepared request modified the configured system or caller history")
	}
}

func namedTool(name string) core.AgentTool {
	return model.NewAgentTool(name, "", func(context.Context, struct{}, model.ToolCall) (model.ToolResponse, error) {
		return model.NewTextResponse(""), nil
	})
}

func TestCodeModePromptFollowsGrants(t *testing.T) {
	for _, tc := range []struct {
		name                string
		tools, want, absent []string
		child               bool
	}{
		{"empty", nil, []string{"# Persistent execution"}, []string{"<codemode>", "tools.sleep", "tools.clara__question__ask", "Swarm delegation"}, false},
		{"async only", []string{"clara__question__ask_async"}, []string{"tools.clara__question__ask_async"}, []string{"tools.clara__question__ask ", "tools.sleep", "# File edits"}, false},
		{"main", []string{"shell", "read", "edit", "write", "clara__terminal__open", "clara__subagent__spawn", "spawn_agent", "wait_agent", "clara__question__ask", "clara__question__ask_async"},
			[]string{"<codemode>", "Promise.allSettled", "exitCode", "directory listings", "return await api(\"clara__terminal\")", "tools.clara__subagent__spawn", "Swarm delegation", "tools.clara__question__ask", "intentional full overwrite"},
			[]string{"spawn_agent", "wait_agent", "followup_task", "display_name", "task_name", "go test ./...", "tools.grep(", "tools.glob(", "tools.read_skill", "tools.fs_instructions"}, false},
		{"services without shell", []string{"mcp__repo__search", "clara__subagent__send", "clara__subagent__answer", "clara__subagent__list"},
			[]string{"<codemode>", "mcp__repo", "tools.clara__subagent__send", "to:\"main\""},
			[]string{"mcp__repo__search", "tools.shell", "Command workflow", "clara__terminal", "clara__subagent__spawn", "tools.read", "tools.write"}, true},
		{"edit only", []string{"edit"}, []string{"# File edits", "oldText", "Batch non-overlapping"}, []string{"Use read", "tools.write", "Use write", "tools.shell"}, true},
		{"child without tools", nil, nil, []string{"# Structured result", "<codemode>", "clara__terminal", "# Delegation", "Use read", "Use glob", "tools.shell"}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := prompt.Config{Mode: prompt.Execute, Subagent: tc.child, RuntimeMode: core.Persistent}
			for _, name := range tc.tools {
				cfg.Tools = append(cfg.Tools, namedTool(name))
			}
			body := prompt.System(cfg)
			for _, text := range tc.want {
				if !strings.Contains(body, text) {
					t.Errorf("missing %q", text)
				}
			}
			for _, text := range tc.absent {
				if strings.Contains(body, text) {
					t.Errorf("unexpected %q", text)
				}
			}
		})
	}
}

func TestQuestionsPreferExistingInformation(t *testing.T) {
	body := prompt.System(prompt.Config{Mode: prompt.Execute, Tools: []core.AgentTool{namedTool("read")}})
	if !strings.Contains(body, "Answer questions directly when you have enough information") || strings.Contains(body, "Inspect each namespace") {
		t.Fatal("the prompt should allow a direct answer without probing tools")
	}
}

func TestCodeModeDescriptionIndependentOfCatalog(t *testing.T) {
	var previous string
	for _, tool := range []string{"read", "mcp__repo__inspect"} {
		var description string
		for _, item := range core.CodeModeDefinitions([]core.AgentTool{namedTool(tool)}) {
			if item.Name == "codemode" {
				description = item.Description
			}
		}
		for _, text := range []string{"async function", "return await api(", "arguments or return types", "await tools.name(args)", "fetch", "timers", "timeout_ms", "max_output_tokens"} {
			if !strings.Contains(description, text) {
				t.Errorf("codemode omitted %q", text)
			}
		}
		if previous != "" && previous != description {
			t.Error("the catalog changed the tool's declaration")
		}
		previous = description
	}
}

func TestCodeModeNamespacePresentation(t *testing.T) {
	for _, count := range []int{1, 100, 400} {
		var items []core.AgentTool
		for i := range count {
			items = append(items, namedTool(fmt.Sprintf("mcp__service%03d__search", i)))
		}
		section := core.CodeModeSection(items)
		if strings.Count(section, "- mcp__service") != count || strings.Contains(section, "__search") {
			t.Errorf("expected every namespace and no member declarations for %d services", count)
		}
		if strings.Contains(section, "Call tools on this MCP server.") != (count == 1) || strings.Contains(section, "…") != (count == 100) {
			t.Errorf("unexpected namespace descriptions for %d services", count)
		}
	}
}

func TestRoleBaseAndConditionalPolicies(t *testing.T) {
	cfg := prompt.Config{Identity: "Clara", Approved: true, Mode: prompt.Execute}
	main := prompt.Base(cfg)
	if !strings.HasPrefix(main, "You are Clara. ") || strings.Replace(main, "Clara.", "Clara Code.", 1) != prompt.Default("base") {
		t.Fatal("host identity changed the shared instructions")
	}
	if strings.Contains(prompt.System(cfg), "approved_plan") {
		t.Fatal("checklist instructions without clara__plan__update")
	}
	cfg.Tools = []core.AgentTool{namedTool("clara__question__ask"), namedTool("write")}
	cfg.Mode = prompt.Plan
	body := prompt.System(cfg)
	if strings.Count(body, "# Structured questions") != 1 || strings.Contains(body, "clara__question__ask_async") || strings.Contains(body, "# File edits") {
		t.Fatal(body)
	}
	cfg.Subagent = true
	child := prompt.System(cfg)
	if !strings.HasPrefix(child, "You are a subagent of Clara.") || strings.Contains(child, "progress updates") || strings.Contains(child, "Structured questions") || strings.Contains(child, "<proposed_plan>") {
		t.Fatal(child)
	}
	for _, base := range []string{"alternate", ""} {
		cfg.Overrides = map[string]string{"base": base}
		if got, _ := prompt.Instructions(cfg); got != base {
			t.Fatalf("base override = %q, want %q", got, base)
		}
	}
}

func TestPrepareUsesEffectiveCatalog(t *testing.T) {
	var request model.Call
	m := summaryModel{input: &request, response: &model.Response{Content: model.ResponseContent{model.TextContent{Text: "done"}}, FinishReason: model.FinishReasonStop}}
	engine := core.NewAgent(m, core.WithTools(namedTool("read"), namedTool("clara__question__ask")))
	config := prompt.Config{Mode: prompt.Execute, Tools: []core.AgentTool{namedTool("shell")}}
	for _, prepare := range []core.PrepareStepFunction{prompt.Prepare(config, nil), prompt.PrepareProviders(config)} {
		for _, active := range [][]string{{"read"}, {}} {
			_, err := engine.Generate(t.Context(), core.AgentCall{Prompt: "find", PrepareStep: prepare, ActiveTools: active})
			if err != nil {
				t.Fatal(err)
			}
			body := windowText(request.Prompt)
			for _, text := range []string{"<codemode>", "SKILL.md"} {
				if strings.Contains(body, text) != (len(active) > 0) {
					t.Fatalf("expected %q to follow %v in %s", text, active, body)
				}
			}
			if strings.Contains(body, "tools.shell") || strings.Contains(body, "tools.clara__question__ask") {
				t.Fatalf("inactive tool guidance: %s", body)
			}
		}
	}
}

type effortModel struct {
	summaryModel
	levels []string
}

func (m effortModel) ReasoningLevels() []string { return m.levels }

func TestSpecialLevelsResolveAtDispatch(t *testing.T) {
	for _, tc := range []struct {
		mode   string
		child  bool
		levels []string
		want   string
	}{
		{"", false, []string{"max", "low"}, "low"},
		{core.Swarm, false, []string{"high", "low", "medium"}, "high"},
		{core.Persistent, false, []string{"xhigh", "low", "max", "high"}, "max"},
		{core.Swarm, false, []string{"quick", "deep"}, "deep"},
		{core.Persistent, false, []string{"none"}, "none"},
		{core.Swarm, false, nil, ""},
		{core.Swarm, true, []string{"high", "low"}, "low"},
		{core.Persistent, true, []string{"low", "max"}, "low"},
	} {
		var request model.Call
		m := effortModel{summaryModel: summaryModel{input: &request, response: &model.Response{
			Content: model.ResponseContent{model.TextContent{Text: "done"}}, FinishReason: model.FinishReasonStop,
		}}, levels: tc.levels}
		engine := core.NewAgent(m, core.WithProviderOptions(model.ProviderOptions{ReasoningEffort: new(model.ReasoningEffortLow)}))
		config := prompt.Config{Mode: prompt.Execute, RuntimeMode: tc.mode, Subagent: tc.child}
		_, err := engine.Generate(t.Context(), core.AgentCall{Prompt: "Check the result", PrepareStep: prompt.Prepare(config, nil)})
		if err != nil {
			t.Fatal(err)
		}
		got := request.ProviderOptions.ReasoningEffort
		if tc.want == "" && got != nil || tc.want != "" && (got == nil || string(*got) != tc.want) {
			t.Errorf("mode %q levels %v got %v, want %q", tc.mode, tc.levels, got, tc.want)
		}
		if strings.Contains(windowText(request.Prompt), "# Swarm") {
			t.Error("delegation guidance leaked into a request without subagent tools")
		}
	}
}
