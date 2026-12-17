package prompt_test

import (
	"context"
	"strings"
	"testing"

	"clara/pkg/core"
	"clara/pkg/core/prompt"
	"clara/pkg/model"
)

func TestSystemSelectsOnlyAvailableCapabilities(t *testing.T) {
	const ask = "request_user_input"
	const instructions = "fs_instructions"
	const skill = "read_skill"
	const stdin = "write_stdin"
	const checklist = "update_plan"
	const goal = "update_goal"
	items := []core.AgentTool{
		namedTool(ask), namedTool(instructions), namedTool(skill), namedTool("exec_command"),
		namedTool(stdin), namedTool(checklist), namedTool(goal), namedTool("spawn_agent"),
		namedTool("read"), namedTool("edit"),
	}
	minimal := prompt.System(prompt.Config{Mode: prompt.Plan})
	for _, name := range []string{ask, instructions, skill, "exec_command", stdin, checklist, goal} {
		if strings.Contains(minimal, name) {
			t.Errorf("minimal prompt references %q", name)
		}
	}
	plan := prompt.System(prompt.Config{Mode: prompt.Plan, Tools: items})
	for _, name := range []string{ask, instructions, skill, "exec_command", stdin, "# Command workflow", "# Delegation", "Current mode: plan", "SSH", "SFTP"} {
		if !strings.Contains(plan, name) {
			t.Errorf("Plan Mode omitted %q", name)
		}
	}
	for _, text := range []string{checklist, goal, "# Anchored file edits", "# Coding workflow"} {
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
	for _, text := range []string{stdin, checklist, goal, "# Anchored file edits", "# Delegation", "Custom workflow."} {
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
		Tools: []core.AgentTool{namedTool("request_user_input"), namedTool("update_plan")},
	}
	plan := prompt.System(config)
	if strings.Count(plan, "\n<proposed_plan>\n# ") != 1 || strings.Count(plan, "\n</proposed_plan>\n") != 1 {
		t.Fatal("expected one proposal example with standalone tags and a Markdown title")
	}
	for _, text := range []string{"# Planning\n", "update_plan", "# Execution checklist"} {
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
	if strings.Contains(execute, "<proposed_plan>") || !strings.Contains(execute, "# Execution checklist") {
		t.Error("expected only checklist instructions during execution")
	}
}

const proactiveNotice = "Proactive delegation is active"

func TestRuntimeWorkflows(t *testing.T) {
	for _, tc := range []struct {
		config prompt.Config
		want   string
	}{
		{prompt.Config{Mode: prompt.Execute}, ""},
		{prompt.Config{Mode: prompt.Execute, RuntimeMode: core.Ultra}, "ultra"},
		{prompt.Config{Mode: prompt.Execute, RuntimeMode: core.Persistent}, "ultra, persistent"},
		{prompt.Config{Mode: prompt.Plan, RuntimeMode: core.Persistent}, "ultra, persistent, exploration, plan"},
		{prompt.Config{Mode: prompt.Execute, RuntimeMode: core.Persistent, Subagent: true}, ""},
		{prompt.Config{Mode: prompt.Plan, RuntimeMode: core.Persistent, Subagent: true}, "exploration, plan_child"},
		{prompt.Config{Mode: prompt.Execute, RuntimeMode: core.Persistent, Role: "reviewer"}, ""},
	} {
		tc.config.Tools = []core.AgentTool{namedTool("spawn_agent")}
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
		if strings.Contains(notice.Text, proactiveNotice) != strings.Contains(tc.want, core.Ultra) {
			t.Errorf("unexpected delegation policy in %q", notice.Text)
		}
	}
}

func TestUltraNoticeRequiresBuiltInPolicyAndSpawnAgent(t *testing.T) {
	config := prompt.Config{Mode: prompt.Execute, RuntimeMode: core.Ultra}
	if strings.Contains(prompt.System(config), proactiveNotice) {
		t.Fatal("unexpected delegation notice without task tools")
	}
	config.Tools = []core.AgentTool{namedTool("subagent_task")}
	if strings.Contains(prompt.System(config), proactiveNotice) {
		t.Fatal("advertised parallel delegation with only a blocking task tool")
	}
	config.Tools = []core.AgentTool{namedTool("spawn_agent")}
	config.Overrides = map[string]string{core.Ultra: "Custom workflow."}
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
