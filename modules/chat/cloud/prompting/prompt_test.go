package prompting_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"clara/ent/cloud/accountpreference"
	"clara/ent/cloud/agentcontext"
	"clara/ent/cloud/message"
	"clara/internal/selected/agent/cloud/agenttest"
	"clara/internal/selected/agent/cloud/demo"
	"clara/internal/selected/agent/cloud/execution"
	heartbeat "clara/internal/selected/agent/cloud/tick"
	remindertools "clara/internal/selected/calendar/agent"
	"clara/internal/selected/calendar/cloud"
	"clara/internal/selected/channels/agent"
	msgcontract "clara/internal/selected/channels/agent/contract"
	chats "clara/internal/selected/chat/cloud"
	"clara/internal/selected/chat/cloud/checkpoint"
	"clara/internal/selected/chat/cloud/composer"
	chatlog "clara/internal/selected/chat/cloud/history"
	"clara/internal/selected/chat/cloud/host"
	"clara/internal/selected/chat/cloud/prompting"
	"clara/internal/selected/chat/cloud/prompts"
	"clara/internal/selected/chat/cloud/roles"
	turnstate "clara/internal/selected/chat/cloud/turn"
	"clara/internal/selected/chat/cloud/usage"
	"clara/internal/selected/knowledge/cloud"
	"clara/internal/selected/models/cloud"
	"clara/internal/selected/storage/cloud"
	"clara/internal/selected/storage/cloud/agentfs"
	"clara/pkg/core/prompt"
	"clara/pkg/model"
	runtool "clara/pkg/tool/run"
)

const memoryReviewInstruction = "Before finishing a substantial task"

func TestAgentAccountIdentityUsesLatestProfile(t *testing.T) {
	s := agenttest.New(t)
	ctx := t.Context()
	chat := agenttest.OrdinaryTest(t, s)
	j := turnstate.Job{Identity: turnstate.Identity{Account: "one", Conversation: chat.ID, Kind: "ordinary"}}
	history := []model.Message{model.NewUserMessage("Hello")}
	initial, err := s.Prompting.Prompt(ctx, j, roles.CodingRole, agentfs.DefaultCwd, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	_, window, err := initial.PrepareWindow(history, prompt.Window{})
	if err != nil {
		t.Fatal(err)
	}
	const name = `林 "<one>"`
	if err := s.DB.Account.UpdateOneID("one").SetDisplayName(name).SetEmail("updated@test.local").Exec(ctx); err != nil {
		t.Fatal(err)
	}
	current, err := s.Prompting.Prompt(ctx, j, roles.CodingRole, agentfs.DefaultCwd, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	messages, window, err := current.PrepareWindow(history, window)
	if err != nil {
		t.Fatal(err)
	}
	policy := agenttest.PromptLayerText(model.Call{Prompt: messages}, model.MessageRoleDeveloper)
	agenttest.RequirePromptText(t, policy, `{"name":"林 \"\u003cone\u003e\"","email":"updated@test.local"}`)
	if strings.Count(policy, "## Identity\n") != 1 || strings.Contains(policy, "one@test.local") || strings.Contains(policy, "two@test.local") {
		t.Fatal("current prompt includes stale, duplicated or foreign identity")
	}
	data, err := window.Marshal()
	if err != nil || strings.Contains(string(data), "updated@test.local") {
		t.Fatalf("identity persisted in the prompt window: %v", err)
	}
	j.Temporary, j.TemporaryPersonalization = true, new(false)
	temporary, err := s.Prompting.Prompt(ctx, j, roles.CodingRole, agentfs.DefaultCwd, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	request, _, err := temporary.PrepareWindow(history, window)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(agenttest.PromptLayerText(model.Call{Prompt: request}, model.MessageRoleDeveloper), "updated@test.local") {
		t.Fatal("identity included with temporary personalization disabled")
	}
}

func TestAgentAccountTimezone(t *testing.T) {
	ctx := t.Context()
	s := agenttest.New(t)
	cal := calendar.New(s.DB)
	settings, err := cal.UpdateSettings(ctx, "one", 0, "America/Los_Angeles", false)
	if err != nil {
		t.Fatal(err)
	}
	chat := agenttest.OrdinaryTest(t, s)
	input := agenttest.SubmitTest(t, s, chat.ID, "Check the time", "steer")
	instant := time.Date(2026, time.July, 1, 1, 0, 0, 0, time.UTC)
	if err := s.DB.Message.Update().Where(message.KeyEQ(input.MessageID)).SetCreatedAt(instant.UnixMilli()).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	language := &agenttest.CapturedPromptModel{Reply: func(ctx context.Context, call model.Call, step int) (model.StreamResponse, error) {
		user := agenttest.PromptLayerText(call, model.MessageRoleUser)
		switch step {
		case 1:
			agenttest.RequirePromptText(t, user, "<timezone>America/Los_Angeles</timezone>", "timestamp=2026-06-30T18:00:00-07:00")
			agenttest.RequirePromptText(t, agenttest.PromptLayerText(call, model.MessageRoleDeveloper), "latest current_date and timezone from environment_context")
			return agenttest.CalendarFixtureCall("clara__source__list", `{}`), nil
		case 2:
			agenttest.RequirePromptText(t, agenttest.MemoryToolResult(t, call, "clara__source__list"), "local:///")
			if _, err := cal.UpdateSettings(ctx, "one", settings.Version, "Asia/Shanghai", false); err != nil {
				return nil, err
			}
			return agenttest.CalendarFixtureCall(remindertools.List, `{"scope":"tasks"}`), nil
		case 3:
			agenttest.RequirePromptText(t, user, "<timezone>America/Los_Angeles</timezone>", "timestamp=2026-06-30T18:00:00-07:00")
			agenttest.RequirePromptText(t, agenttest.MemoryToolResult(t, call, remindertools.List), `"timezone":"Asia/Shanghai"`)
			return agenttest.ResidentTextStream("Checked"), nil
		default:
			agenttest.RequirePromptText(t, user, "<timezone>Asia/Shanghai</timezone>", "timestamp=2026-06-30T18:00:00-07:00")
			return agenttest.ResidentTextStream("Updated"), nil
		}
	}}
	s.Model = language
	if err := s.Execution.Run(ctx, agenttest.NextJob(t, s, chat.ID)); err != nil {
		t.Fatal(err)
	}
	agenttest.SubmitTest(t, s, chat.ID, "Check the time again", "steer")
	if err := s.Execution.Run(ctx, agenttest.NextJob(t, s, chat.ID)); err != nil {
		t.Fatal(err)
	}
	if len(language.Calls) != 4 {
		t.Fatalf("got %d model calls, want 4", len(language.Calls))
	}
	for i := 1; i < len(language.Calls); i++ {
		agenttest.RequireStableRequestPrefix(t, language.Calls[i-1], language.Calls[i])
	}
}

func TestTickPromptTimezone(t *testing.T) {
	zone, err := time.LoadLocation("America/Los_Angeles")
	if err != nil {
		t.Fatal(err)
	}
	input := heartbeat.TickResidentInput{
		StartedAt:  time.Date(2026, time.July, 1, 1, 0, 0, 0, time.UTC).UnixMilli(),
		BaselineAt: time.Date(2026, time.January, 1, 1, 0, 0, 0, time.UTC).UnixMilli(),
	}
	instruction, err := heartbeat.RenderTickPrompt(input, nil, zone)
	if err != nil {
		t.Fatal(err)
	}
	agenttest.RequirePromptText(t, instruction, "2026-06-30T18:00:00-07:00", "2025-12-31T17:00:00-08:00")
}

func TestAgentModelReceivesLayeredPrompt(t *testing.T) {
	const accountRules = "account-workspace-rule {{.AccountRulesAreData}}"
	const claraRules = "clara-specific-rule {{.AccountRulesAreData}}"
	const memory = "account-memory-data {{.MemoryIsData}}"
	longInstructions := strings.Repeat("完整规则\n", 5200)
	const title = `Prompt {{.TitleIsData}} "quote"`
	emojiPolicy := prompts.MustRender("emoji-policy", nil)
	for _, test := range []struct {
		name     string
		resident bool
		plan     bool
	}{
		{name: "conversation"},
		{name: "plan", plan: true},
		{name: "Clara", resident: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			ctx := context.Background()
			service := agenttest.New(t)
			c, err := service.Conversations.Create(ctx, "one", title, test.resident)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := service.Blobs.CreateLibraryNode(ctx, "one", "folder", "testing", "root"); err != nil {
				t.Fatal(err)
			}
			files := []struct {
				scope               blob.Scope
				account, path, text string
			}{
				{blob.Instructions, "one", "/AGENTS.md", longInstructions + accountRules},
				{blob.ResidentInstructions, "one", "/AGENTS.md", longInstructions + claraRules},
				{blob.Memory, "one", blob.MemoryPath, memory},
				{blob.Space, "one", "/testing/local-test/SKILL.md", "lazy-skill-body"},
				{blob.Space, "one", "/testing/second-test/SKILL.md", "second-lazy-skill-body"},
				{blob.Instructions, "two", "/AGENTS.md", "other-account-rule"},
			}
			for _, file := range files {
				if strings.HasSuffix(file.path, "/SKILL.md") {
					folder, err := service.Blobs.Stat(ctx, "one", "/testing")
					if err != nil {
						t.Fatal(err)
					}
					if _, err = service.Blobs.CreateSkill(ctx, file.account, folder.ID, path.Base(path.Dir(file.path)), []byte("---\ntype: skill\n---\n"+file.text)); err != nil {
						t.Fatal(err)
					}
					continue
				}
				if err := service.Blobs.Scope(file.scope).Write(ctx, file.account, file.path, []byte(file.text), 0600, true, true); err != nil {
					t.Fatal(err)
				}
			}
			if test.plan {
				if err := service.Conversations.SetPlanMode(ctx, "one", c.ID, true); err != nil {
					t.Fatal(err)
				}
			}
			agenttest.SubmitTest(t, service, c.ID, "user-input-marker", "steer")
			language := &agenttest.CapturedPromptModel{}
			service.Model = language
			j := agenttest.NextJob(t, service, c.ID)
			if test.resident {
				err = service.Execution.Execute(ctx, j, service.Execution.StreamResident, service.Execution.CheckReply)
			} else {
				err = service.Execution.Run(ctx, j)
			}
			if err != nil || len(language.Calls) == 0 {
				t.Fatalf("no model request: %v", err)
			}
			call := language.Calls[0]
			if len(call.Prompt) < 3 || call.Prompt[1].Role != model.MessageRoleUser {
				t.Fatal("model request lost the framework layer ordering")
			}
			policy := agenttest.RequireDeveloperPrefix(t, call)
			context := agenttest.PromptLayerText(call, model.MessageRoleUser)
			agenttest.RequirePromptText(t, policy, "clara__library__list for directories, file patterns and metadata", "clara__library__search to find literal text", "Continue with offset and the same filters", emojiPolicy)
			agenttest.RequirePromptText(t, policy, "<codemode>", "tools.clara__subagent__spawn", "clara__source__list")
			for _, stale := range []string{"spawn_agent", "subagent_task", "fork_history", "list_acp_sessions", "exec_command", "write_stdin"} {
				if strings.Contains(policy, stale) {
					t.Errorf("obsolete prompt instruction: %s", stale)
				}
			}
			for _, direct := range call.Tools {
				switch direct.GetName() {
				case "read", "view", "edit", "write", "shell", "codemode", "handoff":
				default:
					t.Errorf("unexpected direct tool: %s", direct.GetName())
				}
			}
			if !agenttest.PromptTool(call, "shell") || !agenttest.PromptTool(call, "clara__terminal__open") {
				t.Fatal("no connected hosts changed the workspace tool catalog")
			}
			agenttest.RequirePromptText(t, policy, "device://ID/path", "# Command workflow", "tools.shell", "- clara__terminal", "Commands and terminals require a listed remote host")
			if strings.Contains(policy, "Clara Code") || strings.Contains(policy, "sftp://DEVICE/path") || strings.Contains(context, "<root>device://") {
				t.Error("Cloud advertised the Code identity, disabled SSH or an unavailable desktop")
			}
			for _, item := range agenttest.AvailableTools(call) {
				if item.GetName() == "clara__source__list" {
					description := item.(model.FunctionTool).Description
					if description == "" || strings.Contains(policy, description) {
						t.Errorf("%s description missing from tool or duplicated in developer prompt", item.GetName())
					}
				}
			}
			agenttest.RequirePromptText(t, policy, `{"name":"one","email":"one@test.local"}`)
			if !test.resident {
				agenttest.RequirePromptText(t, policy, "clara-ui", "clara-html", "append a draft", "inline CSS and JavaScript", "Cloud helpers default to general", "tools.clara__question__ask")
			} else if strings.Contains(policy, "clara-ui") || strings.Contains(policy, "clara-html") {
				t.Fatal("interactive reply instructions leaked into personal Agent chat")
			}
			if test.resident {
				agenttest.RequirePromptText(t, policy, "return await tools.clara__message__send(", "await tools.clara__inbox__read(", "await tools.clara__subagent__send(", "Temporary helpers default to researcher")
				agenttest.RequirePromptText(t, policy, prompts.MustRender("face-expression-policy", nil))
				if !agenttest.PromptTool(call, msgcontract.FaceExpressionToolName) {
					t.Fatal("personal Agent lacks Face tool")
				}
			} else if agenttest.PromptTool(call, msgcontract.FaceExpressionToolName) || strings.Contains(policy, "<clara__face__set_expression>") {
				t.Fatal("ordinary conversation received the Face tool or policy")
			}
			ownRules, otherRules := accountRules, claraRules
			if test.resident {
				ownRules, otherRules = claraRules, accountRules
			}
			agenttest.RequirePromptText(t, context, ownRules, "<cwd>local:///mnt</cwd>", "<current_date>", "<timezone>",
				`- "local-test" (source: local:///mnt/testing/local-test/SKILL.md)`,
				`- "second-test" (source: local:///mnt/testing/second-test/SKILL.md)`,
				"user-input-marker")
			for _, unwanted := range []string{"other-account-rule", "lazy-skill-body", otherRules, "/mnt/skills", "/mnt/stickers"} {
				if strings.Contains(context, unwanted) || strings.Contains(policy, unwanted) {
					t.Errorf("unexpected prompt content %q", unwanted)
				}
			}
			child, err := service.Prompting.Prompt(ctx, j, roles.ResearcherRole, agentfs.DefaultCwd, nil, nil)
			if err != nil {
				t.Fatal(err)
			}
			if strings.Contains(child.Base, "one@test.local") {
				t.Fatal("read-only child received account identity")
			}
			if slices.ContainsFunc(child.Fragments, func(f prompt.Fragment) bool { return f.Kind == "interactive_replies" }) {
				t.Fatal("child received interactive reply instructions")
			}
			if !slices.ContainsFunc(child.Fragments, func(f prompt.Fragment) bool { return f.Text == longInstructions+ownRules }) ||
				slices.ContainsFunc(child.Fragments, func(f prompt.Fragment) bool { return f.Text == longInstructions+otherRules }) {
				t.Fatal("researcher did not inherit the parent run's account instructions")
			}
			if test.resident && !slices.ContainsFunc(child.Fragments, func(f prompt.Fragment) bool {
				return f.Role == model.MessageRoleDeveloper && strings.Contains(f.Text, "Only the parent handles user-facing delivery")
			}) {
				t.Fatal("researcher inherited personal delivery rules without parent routing")
			}
			if strings.Contains(policy, ownRules) || strings.Contains(policy, memory) {
				t.Fatal("account-controlled content was promoted to developer policy")
			}
			agenttest.RequirePromptText(t, context, "# MEMORY.md", memory)
			agenttest.RequirePromptText(t, policy, "latest MEMORY.md",
				`Use clara__library__list with type="memory"`, "omit query to browse", "next_cursor as cursor with the same path", "type and query")
			if !agenttest.PromptTool(call, "clara__library__list") || !agenttest.PromptTool(call, "clara__library__stat") || agenttest.PromptTool(call, "memory_index") || agenttest.PromptTool(call, "memory_search") || agenttest.PromptTool(call, "read_skill") {
				t.Fatal("agent did not switch to common file tools")
			}
			if test.plan {
				agenttest.RequirePromptText(t, policy, "# Plan Mode", "# Structured questions", "The chat interface displays approval controls",
					"# Delegation", "Current mode: plan")
				for _, name := range []string{"edit", "write", "clara__subagent__spawn", "clara__plan__update", "clara__source__list"} {
					if !agenttest.PromptTool(call, name) {
						t.Errorf("missing tool %q from the full catalog", name)
					}
				}
				for _, disabled := range []string{"# File edits", "# Coding workflow", "Shell and file mutations are unavailable", memoryReviewInstruction, "Prefer file_send"} {
					if strings.Contains(policy, disabled) {
						t.Errorf("misleading Plan Mode guidance: %s", disabled)
					}
				}
			} else {
				agenttest.RequirePromptText(t, policy, "# File edits", "# Execution checklist", "# Delegation", "local:///mnt/main.go")
				agenttest.RequirePromptText(t, policy, memoryReviewInstruction, "Leave one-off details in chat", "remember, correct or forget before confirming",
					"Edit /MEMORY.md", `first clara__library__list with type="memory"`, "read the closest match", "edit it or write a new note", "Reread and merge after conflicts")
				if !agenttest.PromptTool(call, "read") || !agenttest.PromptTool(call, "edit") || !agenttest.PromptTool(call, "write") {
					t.Fatal("writable Agent lacks the tools to maintain memory")
				}
			}
			if test.resident {
				residentMessageFormat := prompts.MustRender("resident-message-format", nil)
				residentQuoteInstructions := prompts.MustRender("resident-quote", nil)
				residentReceipts := prompts.MustRender("resident-delivery-receipt", nil)
				residentCompletion := prompts.MustRender("resident-reply-completion", nil)
				agenttest.RequirePromptText(t, policy, "resident personal assistant", "conversation companion", "Only messages sent with clara__message__send reach the user")
				agenttest.RequirePromptText(t, policy, residentMessageFormat, "clara__channel__list", "clara__session__send",
					"Omit reply_to by default", "exact #ID on the destination channel",
					"pending or sending", "partial delivery", residentCompletion, "without acknowledgement or reaction",
					"exact message_id", "skip tool alone as the last action", "pending_questions", "pending_plan blocks the queue",
					"internal events without polling")
				for _, detail := range []string{residentReceipts, residentQuoteInstructions, "queue_action=steer", "JPEG, PNG", "quote_unavailable"} {
					if strings.Contains(policy, detail) {
						t.Errorf("personal Agent included deferred tool documentation %q", detail)
					}
				}
				if strings.Contains(policy, "finish_silently") || agenttest.PromptTool(call, "finish_silently") {
					t.Fatal("resident prompt exposed the retired finish tool")
				}
				if strings.Contains(policy, msgcontract.SkipReplyToolName) {
					t.Fatal("resident prompt advertised the skip tool by name independently of the tool list")
				}
				if strings.Contains(policy, "Web already shows the callback card") {
					t.Fatal("resident prompt assumes the user can see delegation callbacks")
				}
				agenttest.RequirePromptText(t, policy, `Your current name as the personal Agent is "Prompt {{.TitleIsData}} \"quote\"".`)
				if strings.Contains(context, host.PromptJSON(title)) {
					t.Fatal("personal Agent name was duplicated in user context")
				}
				for _, absent := range []string{prompt.Base(prompt.Config{Identity: "Clara"}), "# Coding workflow", "# Long-running goal", "# Plan Mode", "<collaboration_mode>", "/files/<id>/", "Prefer file_send"} {
					if strings.Contains(policy, absent) {
						t.Errorf("resident prompt included ordinary Agent policy %q", absent)
					}
				}
				for _, required := range []string{"clara__message__send", "clara__inbox__read", msgcontract.SkipReplyToolName, messaging.MessageReactionTool, "clara__session__send", "clara__plan__get", "clara__plan__update"} {
					if !agenttest.PromptTool(call, required) {
						t.Errorf("resident prompt lacks tool %q", required)
					}
				}
				for _, absent := range []string{"clara__question__ask", "get_goal", "update_goal", "file_send"} {
					if agenttest.PromptTool(call, absent) {
						t.Errorf("resident prompt exposed ordinary Agent tool %q", absent)
					}
				}
				for _, item := range agenttest.AvailableTools(call) {
					switch item.GetName() {
					case "clara__session__send":
						agenttest.RequirePromptText(t, item.(model.FunctionTool).Description, "user_input", "plan")
					case "clara__message__send":
						function := item.(model.FunctionTool)
						agenttest.RequirePromptText(t, function.Description, residentMessageFormat, emojiPolicy, residentQuoteInstructions, residentReceipts, residentCompletion, "find it with clara__context__list", "quote_unavailable", "JPEG, PNG")
						if strings.Contains(function.Description, "finish_silently") || strings.Contains(function.Description, msgcontract.SkipReplyToolName) ||
							strings.Contains(function.Description, "tool to skip the reply") {
							t.Fatal("clara__message__send advertised an extra tool to finish the turn")
						}
						properties, _ := function.InputSchema["properties"].(map[string]any)
						reply, _ := properties["reply_to"].(map[string]any)
						required, _ := function.InputSchema["required"].([]any)
						if reply["type"] != "string" || !slices.Contains(required, any("channel")) || slices.Contains(required, any("reply_to")) {
							t.Fatalf("clara__message__send reply_to must be an optional string: %+v", function.InputSchema)
						}
						attachments, _ := properties["attachments"].(map[string]any)
						items, _ := attachments["items"].(map[string]any)
						alternatives, _ := items["anyOf"].([]any)
						if len(alternatives) != 2 {
							t.Fatalf("clara__message__send must accept typed attachments and paths: %+v", items)
						}
						item, _ := alternatives[0].(map[string]any)
						fields, _ := item["properties"].(map[string]any)
						kind, _ := fields["type"].(map[string]any)
						kinds, _ := kind["enum"].([]any)
						if attachments["type"] != "array" || item["type"] != "object" || fields["path"] == nil || slices.Contains(required, any("text")) ||
							!slices.Equal(kinds, []any{"file", "image", "sticker", "voice", "audio", "video"}) {
							t.Fatalf("clara__message__send attachment schema = %+v", function.InputSchema)
						}
					case msgcontract.SkipReplyToolName:
						function := item.(model.FunctionTool)
						agenttest.RequirePromptText(t, function.Description, "latest incoming Web or channel message", "exact message_id from the incoming message header",
							"without an acknowledgement or reaction", "call this tool alone as your last action")
						properties, _ := function.InputSchema["properties"].(map[string]any)
						messageID, _ := properties["message_id"].(map[string]any)
						required, _ := function.InputSchema["required"].([]any)
						if messageID["type"] != "string" || !slices.Equal(required, []any{"message_id"}) {
							t.Fatalf("clara__message__skip_reply must require the message ID: %+v", function.InputSchema)
						}
					}
				}
				if len(language.Calls) < 2 {
					t.Fatal("the model did not continue after sending its reply")
				}
				for _, afterReply := range language.Calls[1:] {
					if !agenttest.PromptTool(afterReply, msgcontract.SkipReplyToolName) {
						t.Fatal("clara__message__skip_reply definition changed after a visible reply")
					}
				}
			} else {
				if strings.Contains(policy, "Your current name as the personal Agent") {
					t.Fatal("conversation Agent received personal Agent identity")
				}
				if !strings.HasPrefix(policy, prompt.Base(prompt.Config{Identity: "Clara"})) {
					t.Fatal("ordinary Agent lost the shared Clara base")
				}
				if strings.Contains(policy, "clara__message__send") || strings.Contains(policy, "finish_silently") || agenttest.PromptTool(call, "clara__inbox__read") ||
					agenttest.PromptTool(call, "clara__message__send") || agenttest.PromptTool(call, msgcontract.SkipReplyToolName) || agenttest.PromptTool(call, messaging.MessageReactionTool) || agenttest.PromptTool(call, "finish_silently") {
					t.Fatal("resident-only context or tools leaked to a regular Agent")
				}
				if agenttest.PromptTool(call, "get_goal") || agenttest.PromptTool(call, "update_goal") {
					t.Fatal("legacy goal leaked into the ordinary Agent request")
				}
				agenttest.RequirePromptText(t, policy, "/files/<id>/<filename>", "exact libfile_ ID", "Never invent IDs", "%20", "Keep web URLs unchanged")
				if !test.plan {
					agenttest.RequirePromptText(t, policy, "# Coding workflow", "Deliver files with Markdown links", "local:///outputs/result.txt")
				}
			}
			working, err := chatlog.WorkingContext(ctx, service.DB.Client, c.ID)
			if err != nil {
				t.Fatal(err)
			}
			history := working.History
			if strings.Contains(string(history), "# Coding workflow") || strings.Contains(string(history), ownRules) ||
				strings.Contains(string(history), memory) || strings.Contains(string(history), "<environment_context>") {
				t.Fatalf("request-only layers leaked into durable history: %s", history)
			}
		})
	}
}

func TestResidentReplyReminderHandlesIntentionalSilence(t *testing.T) {
	reminder := prompts.MustRender("reply-reminder", execution.ReplyReminderPrompt{MessageID: "#42", ChannelID: "web"})
	agenttest.RequirePromptText(t, reminder, `for input "#42" from channel "web"`, "return await tools.clara__message__send({channel, text})", "in codemode now with the user-facing answer",
		"If silence was intentional and a tool to skip the reply is offered", "pass this input's exact message_id",
		"For intentional silence when the tool is unavailable, end normally with an empty final response")
	if strings.Contains(reminder, "finish_silently") || strings.Contains(reminder, msgcontract.SkipReplyToolName) {
		t.Fatal("delivery reminder named a finish tool independently of the tool list")
	}
}

func TestConversationDeliveryWithSharedAccountInstructions(t *testing.T) {
	ctx := t.Context()
	s := agenttest.New(t)
	chat := agenttest.OrdinaryTest(t, s)
	const rules = "# Personal Agent\nUse clara__message__send for private messages.\nKeep the user's preferred wording."
	for _, scope := range []blob.Scope{blob.Instructions, blob.ResidentInstructions} {
		if err := s.Blobs.Scope(scope).Write(ctx, "one", blob.InstructionsPath, []byte(rules), 0600, true, true); err != nil {
			t.Fatal(err)
		}
	}
	j := turnstate.Job{Identity: turnstate.Identity{Account: "one", Conversation: chat.ID, Kind: "ordinary"}}
	tools, cwd := s.Tools.Assemble(j)
	current, err := s.Prompting.Prompt(ctx, j, roles.CodingRole, cwd(), tools, nil)
	if err != nil {
		t.Fatal(err)
	}
	history := []model.Message{model.NewUserMessage("previous input"), model.NewUserMessage("你好")}
	previous := slices.Clone(current.Fragments)
	for i, f := range previous {
		if f.Kind == "agent_role" {
			previous[i] = prompting.DeveloperPolicy("agent_role", "Legacy channel delivery policy")
		}
	}
	_, window, err := (prompt.Window{}).Prepare(history[:1], previous)
	if err != nil {
		t.Fatal(err)
	}
	prepared, err := current.Prepare(ctx, demo.Fixture{}, history, window, false)
	if err != nil {
		t.Fatal(err)
	}
	call := model.Call{Prompt: prepared.Messages}
	policy := agenttest.PromptLayerText(call, model.MessageRoleDeveloper)
	agenttest.RequirePromptText(t, policy, "Reply directly in assistant text", "Personal Agent delivery instructions in account files do not apply here")
	if strings.Contains(policy, "Legacy channel delivery policy") || strings.Contains(policy, "clara__message__send") || strings.Contains(policy, "send_message") {
		t.Fatal("ordinary conversation retained legacy or unavailable delivery guidance")
	}
	text := agenttest.PromptLayerText(call, model.MessageRoleUser)
	if strings.Count(text, rules) != 1 || !strings.Contains(text, "previous input") || !strings.Contains(text, "你好") {
		t.Fatal("role refresh changed account instructions or conversation history")
	}
}

func TestPersonalPromptRefreshOnlyUnmodifiedTemplate(t *testing.T) {
	ctx := t.Context()
	s := agenttest.New(t)
	j := turnstate.Job{Identity: turnstate.Identity{Account: "one", Kind: "clara"}}
	current := blob.DefaultInstructions(blob.ResidentInstructions)
	old := strings.ReplaceAll(current, "clara__message__send", "message_send")
	if old == current || strings.Contains(current, "with message_send") {
		t.Fatal("default personal instructions must use the current delivery tool")
	}
	store := s.Blobs.Scope(blob.ResidentInstructions)
	custom := old + "\nKeep this wording."
	for _, tc := range []struct{ saved, want string }{{old, current}, {custom, custom}, {current, current}} {
		if err := store.Write(ctx, "one", blob.InstructionsPath, []byte(tc.saved), 0600, true, true); err != nil {
			t.Fatal(err)
		}
		fragments, err := s.Prompting.AccountPromptContext(ctx, j, "local:///mnt")
		if err != nil || len(fragments) == 0 || fragments[0].Text != tc.want {
			t.Fatalf("unexpected personal instructions, fragments=%d, err=%v", len(fragments), err)
		}
		saved, err := s.Workspace.WorkspaceNamespace(j).Read(ctx, agentfs.InstructionsPath)
		if err != nil || string(saved) != tc.saved {
			t.Fatal("prompt preparation changed the account file", err)
		}
	}
}

func TestClaraPromptDropsSharedInstructionsFromSavedWindow(t *testing.T) {
	ctx := t.Context()
	service := agenttest.New(t)
	const formerRules = "legacy-shared-instructions"
	if err := service.Blobs.Scope(blob.Instructions).Write(ctx, "one", blob.InstructionsPath, []byte(formerRules), 0600, false, true); err != nil {
		t.Fatal(err)
	}
	resident, err := service.Conversations.Ensure(ctx, "one")
	if err != nil {
		t.Fatal(err)
	}
	j := turnstate.Job{Identity: turnstate.Identity{Account: "one", Conversation: resident.ID, Kind: "clara"}}
	tools, cwd := service.Tools.Assemble(j)
	current, err := service.Prompting.Prompt(ctx, j, roles.ResidentRole, cwd(), tools, nil)
	if err != nil {
		t.Fatal(err)
	}
	legacy := slices.Clone(current.Fragments)
	for i, fragment := range legacy {
		if fragment.Kind == "permissions_instructions" {
			legacy[i].Text = "<permissions_instructions>\nThe account also has /AGENTS.md (global instructions).\n</permissions_instructions>"
		}
	}
	legacy = append(legacy, prompting.RequestContext("workspace_instructions", "local://"+agentfs.InstructionsPath, "local:///mnt", formerRules))
	memory := checkpoint.MemoryChange{Digest: "retained", Text: "retained-memory-marker"}
	history := []model.Message{model.NewUserMessage("old-input"), model.NewUserMessage("latest-input")}
	_, window, err := (prompt.Window{}).Prepare(history[:1], legacy)
	if err != nil {
		t.Fatal(err)
	}
	_, window, err = window.Prepare(history, append(legacy, memory.Fragment()))
	if err != nil {
		t.Fatal(err)
	}
	prepared, err := current.Prepare(ctx, demo.Fixture{}, history, window, false)
	if err != nil {
		t.Fatal(err)
	}
	call := model.Call{Prompt: prepared.Messages}
	policy := agenttest.PromptLayerText(call, model.MessageRoleDeveloper)
	if strings.Count(policy, current.Base) != 1 || strings.Contains(string(prepared.ContextState), "resident personal assistant") {
		t.Fatal("Clara's base was duplicated or saved in the prompt window")
	}
	text := agenttest.PromptLayerText(call, model.MessageRoleUser)
	if strings.Contains(text, formerRules) || strings.Contains(string(prepared.ContextState), formerRules) {
		t.Fatal("Clara's saved prompt window replayed the former shared instructions")
	}
	if !strings.Contains(text, "old-input\nretained-memory-marker\nlatest-input") {
		t.Fatalf("saved memory lost its input anchor: %q", text)
	}
}

func TestAgentPromptWindowAppendsModeAfterCapabilityRefresh(t *testing.T) {
	ctx := context.Background()
	service := agenttest.New(t)
	c, err := service.Conversations.Create(ctx, "one", "Context window", false)
	if err != nil {
		t.Fatal(err)
	}
	agenttest.SubmitTest(t, service, c.ID, "first-run-marker", "steer")
	language := &agenttest.CapturedPromptModel{Reply: func(_ context.Context, _ model.Call, step int) (model.StreamResponse, error) {
		if step == 1 {
			return agenttest.ResidentPartsStream(
				agenttest.FixtureToolCall("update-plan-1", "clara__plan__update", "{\"plan\":[{\"step\":\"checklist-marker\",\"status\":\"in_progress\"}]}"),
				model.StreamPart{Type: model.StreamPartTypeFinish, FinishReason: model.FinishReasonToolCalls},
			), nil
		}
		return agenttest.ResidentTextStream("completed fixture"), nil
	}}
	service.Model = language
	if err := service.Execution.Run(ctx, agenttest.NextJob(t, service, c.ID)); err != nil {
		t.Fatal(err)
	}
	if len(language.Calls) != 2 {
		t.Fatalf("expected two requests, got %d", len(language.Calls))
	}
	second := language.Calls[1]
	if agenttest.RequireDeveloperPrefix(t, language.Calls[0]) != agenttest.RequireDeveloperPrefix(t, second) {
		t.Fatal("a checklist update changed the leading developer message")
	}
	promptText := agenttest.PromptLayerText(second, model.MessageRoleUser)
	if strings.Count(promptText, "<environment_context>") != 1 {
		t.Fatal("unchanged environment was duplicated")
	}
	resultAt, contextAt := -1, -1
	for i, message := range second.Prompt {
		if message.Role == model.MessageRoleTool {
			resultAt = i
		}
		if message.Role == model.MessageRoleUser {
			text := agenttest.PromptLayerText(model.Call{Prompt: []model.Message{message}}, model.MessageRoleUser)
			if strings.Contains(text, "<execution_plan>") && strings.Contains(text, "checklist-marker") {
				contextAt = i
			}
		}
	}
	if resultAt < 0 || contextAt <= resultAt {
		t.Fatal("updated checklist was missing or inserted before the tool result")
	}
	working, err := chatlog.WorkingContext(ctx, service.DB.Client, c.ID)
	if err != nil {
		t.Fatal(err)
	}
	var history []model.Message
	if err := json.Unmarshal(working.History, &history); err != nil {
		t.Fatal(err)
	}
	oldWindow, err := prompt.LoadWindow(working.PromptWindow)
	if err != nil || !oldWindow.Matches(history) {
		t.Fatalf("expected a matching prompt window: %v", err)
	}
	fragments := append(slices.Clone(oldWindow.Snapshot), prompting.DeveloperPolicy("clara__face__set_expression", prompts.MustRender("face-expression-policy", nil)))
	_, oldWindow, err = (prompt.Window{}).Prepare(history, fragments)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := oldWindow.Marshal()
	if err != nil {
		t.Fatal(err)
	}
	if err := service.DB.AgentContext.UpdateOneID(working.ID).SetPromptWindow(raw).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	agenttest.SubmitTest(t, service, c.ID, "resumed-run-marker", "steer")
	if err := service.Execution.Run(ctx, agenttest.NextJob(t, service, c.ID)); err != nil {
		t.Fatal(err)
	}
	if len(language.Calls) != 3 {
		t.Fatalf("expected a resumed execution request, got %d calls", len(language.Calls))
	}
	resumed := language.Calls[2]
	if strings.Contains(agenttest.PromptLayerText(resumed, model.MessageRoleDeveloper), "<clara__face__set_expression>") || agenttest.PromptTool(resumed, msgcontract.FaceExpressionToolName) {
		t.Fatal("the saved prompt window restored the obsolete Face capability")
	}
	agenttest.RequirePromptText(t, agenttest.PromptLayerText(resumed, model.MessageRoleUser), "first-run-marker", "resumed-run-marker")
	if err := service.Conversations.SetPlanMode(ctx, "one", c.ID, true); err != nil {
		t.Fatal(err)
	}
	agenttest.SubmitTest(t, service, c.ID, "second-run-marker", "steer")
	if err := service.Execution.Run(ctx, agenttest.NextJob(t, service, c.ID)); err != nil {
		t.Fatal(err)
	}
	if len(language.Calls) != 4 {
		t.Fatalf("expected a Plan Mode request, got %d calls", len(language.Calls))
	}
	plan := language.Calls[3]
	agenttest.RequireStableRequestPrefix(t, resumed, plan)
	policy := agenttest.PromptLayerText(model.Call{Prompt: plan.Prompt[len(resumed.Prompt):]}, model.MessageRoleDeveloper)
	agenttest.RequirePromptText(t, policy, "# Plan Mode", "Current mode: plan")
	if strings.Contains(policy, "Current mode: execute") || strings.Contains(policy, "# Coding workflow") {
		t.Fatal("new Plan Mode instructions include execution guidance")
	}
	agenttest.RequirePromptText(t, agenttest.PromptLayerText(plan, model.MessageRoleUser), "first-run-marker", "second-run-marker")
}

func TestAgentModelDropsLegacyHostMessagesAndRecoversPromptWindow(t *testing.T) {
	ctx := context.Background()
	service := agenttest.New(t)
	c, err := service.Conversations.Create(ctx, "one", "Legacy context", false)
	if err != nil {
		t.Fatal(err)
	}
	legacy := model.NewUserMessage("legacy-request-only-context")
	legacy.Metadata = &model.MessageMetadata{Kind: "context"}
	history, err := json.Marshal([]model.Message{model.NewSystemMessage("legacy-system"), model.NewDeveloperMessage("legacy-developer"),
		legacy, model.NewUserMessage("keep-legacy-user")})
	if err != nil {
		t.Fatal(err)
	}
	if err := service.DB.AgentContext.Update().Where(agentcontext.ConversationIDEQ(c.ID)).SetHistory(history).SetPromptWindow([]byte("{}")).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	agenttest.SubmitTest(t, service, c.ID, "next input", "steer")
	language := &agenttest.CapturedPromptModel{}
	service.Model = language
	if err := service.Execution.Run(ctx, agenttest.NextJob(t, service, c.ID)); err != nil {
		t.Fatal(err)
	}
	if len(language.Calls) != 1 {
		t.Fatalf("expected recovered model request, got %d calls", len(language.Calls))
	}
	wire, err := json.Marshal(language.Calls[0].Prompt)
	if err != nil {
		t.Fatal(err)
	}
	working, err := chatlog.WorkingContext(ctx, service.DB.Client, c.ID)
	if err != nil {
		t.Fatal(err)
	}
	history = working.History
	for _, output := range []string{string(wire), string(history)} {
		agenttest.RequirePromptText(t, output, "keep-legacy-user")
		for _, stale := range []string{"legacy-system", "legacy-developer", "legacy-request-only-context"} {
			if strings.Contains(output, stale) {
				t.Errorf("legacy host message %q was replayed", stale)
			}
		}
	}
}

func TestResearcherReceivesFrameworkWithReadOnlyTools(t *testing.T) {
	ctx := context.Background()
	service := agenttest.New(t)
	c, err := service.Conversations.Create(ctx, "one", "Delegation", false)
	if err != nil {
		t.Fatal(err)
	}
	agenttest.SubmitTest(t, service, c.ID, "parent-input-marker", "steer")
	language := &agenttest.CapturedPromptModel{Reply: func(_ context.Context, _ model.Call, step int) (model.StreamResponse, error) {
		if step == 1 {
			return agenttest.ResidentPartsStream(
				agenttest.FixtureToolCall("prompt-child", "clara__subagent__spawn", "{\"wait\":true,\"name\":\"research_prompt\",\"role\":\"researcher\",\"task\":\"child-assignment-marker\"}"),
				model.StreamPart{Type: model.StreamPartTypeFinish, FinishReason: model.FinishReasonToolCalls},
			), nil
		}
		return agenttest.ResidentTextStream("checked fixture"), nil
	}}
	service.Model = language
	if err := service.Execution.Run(ctx, agenttest.NextJob(t, service, c.ID)); err != nil {
		t.Fatal(err)
	}
	if len(language.Calls) != 3 {
		t.Fatalf("expected parent, researcher and parent requests, got %d", len(language.Calls))
	}
	child := language.Calls[1]
	policy := agenttest.RequireDeveloperPrefix(t, child)
	agenttest.RequirePromptText(t, policy, prompt.Base(prompt.Config{Identity: "Clara", Subagent: true}), "temporary read-only researcher", "<codemode>", "tools.clara__subagent__send")
	for _, hidden := range []string{"# Delegation", "clara__reminder__make", "tools.pdf_read(", "tools.pwd(", "# Command workflow"} {
		if strings.Contains(policy, hidden) {
			t.Errorf("researcher received ungranted capability %q", hidden)
		}
	}
	agenttest.RequirePromptText(t, policy, "clara__library__list for directories, file patterns and metadata", "read-only filesystem access",
		`Use clara__library__list with type="memory"`, "next_cursor as cursor")
	agenttest.RequirePromptText(t, agenttest.PromptLayerText(child, model.MessageRoleUser), "child-assignment-marker")
	if strings.Contains(policy, memoryReviewInstruction) || !agenttest.PromptTool(child, "clara__library__search") || !agenttest.PromptTool(child, "clara__library__list") {
		t.Fatal("researcher lacks read-only memory access or received maintenance instructions")
	}
	for _, absent := range []string{"edit", "write", "shell", "clara__message__send", msgcontract.SkipReplyToolName, "spawn_agent", "update_goal", msgcontract.FaceExpressionToolName, "finish_silently"} {
		if agenttest.PromptTool(child, absent) {
			t.Errorf("researcher request advertised %s", absent)
		}
	}
	if strings.Contains(policy, "<clara__face__set_expression>") {
		t.Fatal("researcher received Face guidance without its tool")
	}
}

func TestAgentReportsSurviveContextRecovery(t *testing.T) {
	history := []model.Message{
		model.NewUserMessage("start task"),
		{Role: model.MessageRoleAssistant, Content: []model.MessagePart{model.TextPart{Text: "checking"}}},
	}
	_, initial, err := (prompt.Window{}).Prepare(history[:1], nil)
	if err != nil {
		t.Fatal(err)
	}
	report := prompting.RequestContext("agent_reports", "task manager", "", "child finished checking")
	_, rejected, err := initial.Prepare(history, []prompt.Fragment{report})
	if err != nil {
		t.Fatal(err)
	}
	runtime := &runtool.Runtime{}
	p := prompting.Request{Fragments: runtime.PrepareStep(nil, history, rejected.Snapshot, true)}
	result, err := p.Prepare(t.Context(), &agenttest.PromptBudgetModel{Window: 128000}, history, rejected, true)
	if err != nil {
		t.Fatal(err)
	}
	user := agenttest.PromptLayerText(model.Call{Prompt: result.Messages}, model.MessageRoleUser)
	if strings.Count(user, report.Text) != 1 {
		t.Fatalf("expected one report after recovery, got %q", user)
	}
}

func TestAgentPromptBudgetIncludesFrameworkAndHostContext(t *testing.T) {
	ctx := context.Background()
	service := agenttest.New(t)
	c, err := service.Conversations.Create(ctx, "one", "Prompt budget", false)
	if err != nil {
		t.Fatal(err)
	}
	rules := "account-instruction-marker\n" + strings.Repeat("account instruction ", 2700)
	if err := service.Blobs.Scope(blob.Instructions).Write(ctx, "one", "/AGENTS.md", []byte(rules), 0600, true, true); err != nil {
		t.Fatal(err)
	}
	old := []model.Message{
		model.NewUserMessage("old input"),
		{Role: model.MessageRoleAssistant, Content: []model.MessagePart{model.TextPart{Text: "old-context-marker " + strings.Repeat("old detail ", 9000)}}},
	}
	history, err := json.Marshal(old)
	if err != nil {
		t.Fatal(err)
	}
	agenttest.WriteTestMemory(t, service, "obsolete-memory-marker")
	oldMemory, err := service.Prompting.ReadMemoryChange(ctx, turnstate.Job{Identity: turnstate.Identity{Account: "one"}}, &checkpoint.State{})
	if err != nil || oldMemory == nil {
		t.Fatalf("old memory: %+v, %v", oldMemory, err)
	}
	j := turnstate.Job{Identity: turnstate.Identity{Account: "one", Conversation: c.ID}}
	tools, _ := service.Tools.Assemble(j)
	assembled, err := service.Prompting.Prompt(ctx, j, roles.CodingRole, "", tools, nil)
	if err != nil {
		t.Fatal(err)
	}
	_, previous, err := (prompt.Window{}).Prepare(old, append(assembled.Fragments, oldMemory.Fragment()))
	if err != nil {
		t.Fatal(err)
	}
	window, err := previous.Marshal()
	if err != nil {
		t.Fatal(err)
	}
	if err := service.DB.AgentContext.Update().Where(agentcontext.ConversationIDEQ(c.ID)).SetHistory(history).SetPromptWindow(window).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	agenttest.WriteTestMemory(t, service, "")
	// The original transcript fits on its own. Account instructions alone push it past the window.
	transcript, err := prompt.Measure("", old, nil)
	if err != nil {
		t.Fatal(err)
	}
	language := &agenttest.PromptBudgetModel{Window: transcript.Tokens + int64(len(rules))/8}
	service.Model = language
	agenttest.SubmitTest(t, service, c.ID, "current input marker", "steer")
	if err := service.Execution.Run(ctx, agenttest.NextJob(t, service, c.ID)); err != nil {
		t.Fatal(err)
	}
	if !language.Summary || language.SawMemory || language.SawPending || len(language.Calls) != 1 {
		t.Fatalf("unexpected compacted request: summary=%v, stale memory=%v, pending input=%v, requests=%d", language.Summary, language.SawMemory, language.SawPending, len(language.Calls))
	}
	call := language.Calls[0]
	agenttest.RequirePromptText(t, agenttest.PromptLayerText(call, model.MessageRoleDeveloper), prompt.Base(prompt.Config{Identity: "Clara"}), "# Coding workflow")
	agenttest.RequirePromptText(t, agenttest.PromptLayerText(call, model.MessageRoleUser), "account-instruction-marker", "compressed handoff", "current input marker")
	agenttest.RequireMemoryImmediatelyBefore(t, call, "MEMORY.md is now empty", "current input marker")
	working, err := chatlog.WorkingContext(ctx, service.DB.Client, c.ID)
	if err != nil {
		t.Fatal(err)
	}
	history = working.History
	durable := string(history)
	agenttest.RequirePromptText(t, durable, "compressed handoff", "current input marker")
	if strings.Index(durable, "compressed handoff") > strings.Index(durable, "current input marker") {
		t.Fatal("pending input was placed before the handoff")
	}
	if strings.Contains(durable, "account-instruction-marker") || strings.Contains(durable, "old-context-marker") || strings.Contains(durable, "# Coding workflow") {
		t.Fatal("compaction persisted request-only context or retained the old transcript")
	}
}

func TestModeJournalAcrossApprovalAndMemoryChanges(t *testing.T) {
	ctx := t.Context()
	s := agenttest.New(t)
	chat := agenttest.OrdinaryTest(t, s)
	language := &agenttest.CapturedPromptModel{}
	s.Model = language
	run := func() {
		t.Helper()
		if err := s.Execution.Run(ctx, agenttest.NextJob(t, s, chat.ID)); err != nil {
			t.Fatal(err)
		}
	}
	input := func(text string) string {
		t.Helper()
		submission := agenttest.SubmitTest(t, s, chat.ID, text, "steer")
		run()
		return chatlog.AnswerMessageKey(submission.TurnID)
	}
	input("initial execution")
	if err := s.Conversations.SetPlanMode(ctx, "one", chat.ID, true); err != nil {
		t.Fatal(err)
	}
	first := len(language.Calls)
	agenttest.SubmitTest(t, s, chat.ID, "first planned input", "steer")
	j := agenttest.NextJob(t, s, chat.ID)
	state, err := s.Execution.Begin(ctx, j)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Execution.Receive(ctx, j, state); err != nil {
		t.Fatal(err)
	}
	agenttest.WriteTestMemory(t, s, "next memory version")
	agenttest.SubmitTest(t, s, chat.ID, "later steering input", "steer")
	if err := s.Execution.Run(ctx, j); err != nil {
		t.Fatal(err)
	}
	call := language.Calls[first]
	agenttest.RequireMemoryImmediatelyBefore(t, call, "next memory version", "later steering input")
	firstInput := slices.IndexFunc(call.Prompt, func(message model.Message) bool {
		return strings.Contains(agenttest.PromptLayerText(model.Call{Prompt: []model.Message{message}}, model.MessageRoleUser), "first planned input")
	})
	if firstInput < 0 || !strings.Contains(agenttest.PromptLayerText(model.Call{Prompt: call.Prompt[:firstInput]}, model.MessageRoleDeveloper), "Current mode: plan") {
		t.Fatal("mode change missing before the first input in a batch")
	}
	proposal := input("PLAN_TEST")
	if _, err := s.Conversations.ApprovePlan(ctx, "one", chat.ID, proposal, nil); err != nil {
		t.Fatal(err)
	}
	run()
	if err := s.Conversations.SetPlanMode(ctx, "one", chat.ID, true); err != nil {
		t.Fatal(err)
	}
	input("plan another change")
	if err := s.Conversations.SetPlanMode(ctx, "one", chat.ID, false); err != nil {
		t.Fatal(err)
	}
	input("back to execution")
	for i := 1; i < len(language.Calls); i++ {
		agenttest.RequireStableRequestPrefix(t, language.Calls[i-1], language.Calls[i])
	}
	policy := agenttest.PromptLayerText(language.Calls[len(language.Calls)-1], model.MessageRoleDeveloper)
	if strings.Count(policy, "Current mode: execute") != 3 || strings.Count(policy, "Current mode: plan") != 2 ||
		strings.Count(policy, "<approved_plan_workflow>") != 1 || strings.Count(policy, prompt.Base(prompt.Config{Identity: "Clara"})) != 1 {
		t.Fatal("mode journal omitted or repeated a transition")
	}
}

func TestModeSwitchPreservesRelayRequestPrefix(t *testing.T) {
	for _, protocol := range []string{"responses", "completions"} {
		t.Run(protocol, func(t *testing.T) {
			ctx := t.Context()
			s := agenttest.New(t)
			chat := agenttest.OrdinaryTest(t, s)
			type request struct {
				Input, Messages []json.RawMessage
				Tools           json.RawMessage
			}
			frames := make(chan request, 1)
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var frame request
				if err := json.NewDecoder(r.Body).Decode(&frame); err != nil {
					t.Error(err)
				}
				if protocol == "completions" {
					frame.Input = frame.Messages
				}
				select {
				case frames <- frame:
				default:
					t.Error("unexpected extra request")
				}
				agenttest.WriteImageViewFixtureResponse(t, w, protocol == "completions", nil)
			}))
			t.Cleanup(upstream.Close)
			agenttest.UseTestModelRelay(t, s, upstream.URL, protocol)
			var previous request
			modes := []bool{false, true, true, false, true}
			for i, plan := range modes {
				if err := s.Conversations.SetPlanMode(ctx, "one", chat.ID, plan); err != nil {
					t.Fatal(err)
				}
				agenttest.SubmitTest(t, s, chat.ID, strings.Repeat("check", i+1), "steer")
				if err := s.Execution.Run(ctx, agenttest.NextJob(t, s, chat.ID)); err != nil {
					t.Fatal(err)
				}
				var next request
				select {
				case next = <-frames:
				default:
					t.Fatal("request did not reach the relay upstream")
				}
				n := len(previous.Input)
				if len(next.Input) <= n || n > 0 && !reflect.DeepEqual(previous.Input, next.Input[:n]) {
					t.Fatalf("request %d changed prior messages", i)
				}
				if len(next.Tools) == 0 || i > 0 && !bytes.Equal(previous.Tools, next.Tools) {
					t.Fatalf("request %d changed the tool catalog", i)
				}
				delta, err := json.Marshal(next.Input[n:])
				want := 1
				if i > 0 && plan == modes[i-1] {
					want = 0
				}
				if err != nil || bytes.Count(delta, []byte("Current mode:")) != want {
					t.Fatalf("request %d has a missing or repeated mode prompt", i)
				}
				previous = next
			}
		})
	}
}

func TestPromptSuggestionRelayPrefix(t *testing.T) {
	for _, protocol := range []string{"responses", "completions"} {
		for _, key := range []string{"", "channel-key"} {
			t.Run(protocol+"/"+key, func(t *testing.T) {
				ctx := t.Context()
				s := agenttest.New(t)
				type request struct {
					Input, Messages     []json.RawMessage
					Tools, Instructions json.RawMessage
					Model               string
					Key                 string `json:"prompt_cache_key"`
					Effort              string `json:"reasoning_effort"`
					Reasoning           struct{ Effort string }
					Choice              string `json:"tool_choice"`
				}
				frames := make(chan request, 5)
				upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					var frame request
					if err := json.NewDecoder(r.Body).Decode(&frame); err != nil {
						t.Error(err)
					}
					if protocol == "completions" {
						frame.Input = frame.Messages
					} else {
						frame.Effort = frame.Reasoning.Effort
					}
					select {
					case frames <- frame:
					default:
						t.Error("unexpected extra prediction")
					}
					if frame.Choice != "none" {
						agenttest.WriteImageViewFixtureResponse(t, w, protocol == "completions", nil)
						return
					}
					if protocol == "completions" {
						w.Header().Set("Content-Type", "text/event-stream")
						fmt.Fprint(w, "data: "+`{"id":"cmpl_draft","model":"fixture","choices":[{"index":0,"delta":{"content":"Predicted draft"},"finish_reason":"stop"}],"usage":{"prompt_tokens":12,"completion_tokens":2,"total_tokens":14,"prompt_tokens_details":{"cached_tokens":8}}}`+"\n\ndata: [DONE]\n\n")
						return
					}
					w.Header().Set("Content-Type", "application/json")
					fmt.Fprint(w, `{"id":"resp_draft","object":"response","model":"fixture","status":"completed","output":[{"id":"msg_draft","type":"message","role":"assistant","content":[{"type":"output_text","text":"Predicted draft"}]}],"usage":{"input_tokens":12,"output_tokens":2,"total_tokens":14,"input_tokens_details":{"cached_tokens":8}}}`)
				}))
				t.Cleanup(upstream.Close)
				var parameters *string
				if key != "" {
					parameters = new(`{"prompt_cache_key":"channel-key"}`)
				}
				agenttest.UseTestModelRelayChannel(t, s, upstream.URL, protocol, relay.Model{
					Efforts: []string{"high"}, AllRequestsPrompt: "model-all", AgentPrompt: "model-agent",
				}, parameters)
				send := func(id, text string) {
					t.Helper()
					if _, err := s.Conversations.Submit(ctx, "one", id, chats.SubmitInput{Text: text, Mode: "steer", Selection: &composer.ModelSelection{Alias: "fixture", Effort: "high"}}); err != nil {
						t.Fatal(err)
					}
					if err := s.Workers.Dispatch(ctx); err != nil {
						t.Fatal(err)
					}
					s.Background.Wait()
				}
				chat := agenttest.OrdinaryTest(t, s)
				send(chat.ID, "inspect images")
				if got := s.DB.Conversation.GetX(ctx, chat.ID); got.PromptSuggestion != "Predicted draft" || len(frames) != 2 {
					t.Fatalf("prediction = %q, calls = %d", got.PromptSuggestion, len(frames))
				}
				if usage, err := usage.ReadLatestContextUsage(ctx, s.DB.Client, chat.ID); err != nil || usage == nil || usage.Calls != 1 || usage.CacheReadTokens != 0 {
					t.Fatalf("prediction changed context usage: %+v, %v", usage, err)
				}
				if tokens, err := usage.MonthUsage(ctx, s.DB.Client, "one"); err != nil || tokens != 14 {
					t.Fatalf("prediction tokens = %d, err = %v", tokens, err)
				}
				s.DB.AccountPreference.Update().Where(accountpreference.AccountIDEQ("one")).SetComposer([]byte(`{"defaultPlanMode":false,"promptSuggestions":false}`)).ExecX(ctx)
				send(chat.ID, "real follow-up")
				control := agenttest.OrdinaryTest(t, s)
				send(control.ID, "inspect images")
				send(control.ID, "real follow-up")
				if len(frames) != 5 {
					t.Fatalf("received %d calls, want 5", len(frames))
				}
				main, prediction, next, baseline, reference := <-frames, <-frames, <-frames, <-frames, <-frames
				for _, frame := range []request{main, prediction, next, baseline, reference} {
					input, err := json.Marshal(frame.Input)
					if err != nil || bytes.Count(input, []byte("model-all")) != 1 || bytes.Count(input, []byte("model-agent")) != 1 {
						t.Fatal("expected both model prompts exactly once")
					}
					if frame.Key != key || frame.Model != "fixture" || frame.Effort != "high" || len(frame.Tools) == 0 ||
						!bytes.Equal(frame.Tools, main.Tools) || !bytes.Equal(frame.Instructions, main.Instructions) {
						t.Fatalf("request options changed: key %q, model %q, effort %q", frame.Key, frame.Model, frame.Effort)
					}
				}
				n := len(main.Input)
				if n == 0 || len(prediction.Input) != n+2 || len(next.Input) != n+2 ||
					!reflect.DeepEqual(main.Input, prediction.Input[:n]) || !reflect.DeepEqual(prediction.Input[:n+1], next.Input[:n+1]) ||
					!bytes.Contains(prediction.Input[n], []byte("Images inspected.")) {
					t.Fatalf("main, prediction and next prefixes differ, lengths %d/%d/%d", n, len(prediction.Input), len(next.Input))
				}
				if len(baseline.Input) != n || len(reference.Input) != len(next.Input) || !reflect.DeepEqual(reference.Input[:n], baseline.Input) ||
					!bytes.Equal(reference.Input[n], next.Input[n]) {
					t.Fatal("prediction changed the stored prefix")
				}
				// Only the independent chats' message IDs and timestamps differ.
				_, actual, _ := bytes.Cut(next.Input[n+1], []byte(" event=user]"))
				_, expected, _ := bytes.Cut(reference.Input[n+1], []byte(" event=user]"))
				if !bytes.Equal(actual, expected) || !bytes.Contains(actual, []byte("real follow-up")) || bytes.Equal(next.Input[n+1], prediction.Input[n+1]) {
					t.Fatal("prediction changed the next real turn")
				}
			})
		}
	}
}

func TestCloudPromptHonorsSubagentToolGrant(t *testing.T) {
	for _, test := range []struct {
		name       string
		tools      []string
		structured bool
	}{
		{"text only", []string{}, false},
		{"reply only", []string{}, true},
		{"read and reply", []string{"read"}, true},
	} {
		t.Run(test.name, func(t *testing.T) {
			service := agenttest.New(t)
			service.Knowledge = knowledge.New(service.DB, service.Blobs)
			agenttest.WriteTestMemory(t, service, "parent-memory-marker")
			chat := agenttest.OrdinaryTest(t, service)
			agenttest.SubmitTest(t, service, chat.ID, "Inspect the supplied text", "steer")
			language := &agenttest.CapturedPromptModel{Reply: func(_ context.Context, _ model.Call, step int) (model.StreamResponse, error) {
				switch step {
				case 1:
					input := map[string]any{"name": "check", "task": "Reply with ok", "once": true, "tools": test.tools}
					if test.structured {
						input["schema"] = json.RawMessage(`{"type":"object","properties":{"ok":{"type":"boolean"}},"required":["ok"]}`)
					}
					return agenttest.WebFixtureCall("clara__subagent__spawn", host.PromptJSON(input)), nil
				case 2:
					if !test.structured {
						return agenttest.ResidentTextStream("ok"), nil
					}
					return agenttest.ResidentTextStream(`{"ok":true}`), nil
				default:
					return agenttest.ResidentTextStream("Checked"), nil
				}
			}}
			service.Model = language
			if err := service.Execution.Run(t.Context(), agenttest.NextJob(t, service, chat.ID)); err != nil {
				t.Fatal(err)
			}
			if len(language.Calls) != 3 {
				t.Fatalf("expected parent, child, parent, got %d", len(language.Calls))
			}
			child := language.Calls[1]
			policy := agenttest.RequireDeveloperPrefix(t, child)
			agenttest.RequirePromptText(t, policy, "You are a subagent of Clara.")
			if strings.Contains(agenttest.PromptLayerText(child, model.MessageRoleUser), "Return only a JSON object matching this schema") != test.structured {
				t.Error("structured reply instructions did not match the grant")
			}
			user := agenttest.PromptLayerText(child, model.MessageRoleUser)
			if len(test.tools) == 0 {
				agenttest.CheckDirectTools(t, child)
				for _, extra := range []string{"<codemode>", "<knowledge_policy>", "<account_memory>", "<filesystem>", "parent-memory-marker", "/MEMORY.md"} {
					if strings.Contains(policy+user, extra) {
						t.Errorf("answer-only child received unrelated context %q", extra)
					}
				}
				if len(child.ScriptTools) != 0 {
					t.Fatal("answer-only child received a script catalog")
				}
			} else {
				agenttest.CheckDirectTools(t, child, "codemode", "read")
				agenttest.RequirePromptText(t, policy, "<codemode>", "tools.read", "<knowledge_policy>", "<account_memory>")
				agenttest.RequirePromptText(t, user, "parent-memory-marker")
				if !agenttest.PromptTool(child, "read") {
					t.Fatal("missing granted read")
				}
			}
			for _, hidden := range []string{"<knowledge_updates>", "<memory_updates>", "type=page", "clara__library__list", "clara__library__search", "tools.search", "# Command workflow", "# File search", "# File edits", "# Delegation", "tools.pwd(", "tools.view(", "clara__reminder__make", "tools.pdf_read(", "tools.copy(", "clara__terminal"} {
				if strings.Contains(policy, hidden) {
					t.Errorf("restricted child received %q", hidden)
				}
			}
		})
	}
}

func TestRuntimeReminderProjectionPreservesHistory(t *testing.T) {
	for _, test := range []struct{ kind, old, want string }{
		{"reply_reminder", "Runtime delivery reminder: use tools.message_send({channel, text})", "Runtime delivery reminder: use tools.clara__message__send({channel, text})"},
		{"review_reminder", `These reports have unchecked acceptance criteria. Use clara__review__report and clara__review__submit to verify them. Report IDs: ["a","b"]`, msgcontract.ReviewReminderText + `["a","b"]`},
	} {
		generated := model.NewUserMessage(test.old)
		generated.Metadata = &model.MessageMetadata{Kind: test.kind, TurnID: "turn"}
		history := []model.Message{generated, model.NewUserMessage(test.old)}
		before := host.PromptJSON(history)
		got := (prompting.Request{}).Project(history, nil)
		want := model.NewUserMessage(test.want)
		want.Metadata = generated.Metadata
		if !reflect.DeepEqual(got[0], want) || !reflect.DeepEqual(got[1], history[1]) || host.PromptJSON(history) != before {
			t.Fatalf("%s changed history or projected the wrong guidance: %s", test.kind, host.PromptJSON(got))
		}
		if !reflect.DeepEqual((prompting.Request{}).Project(got, nil), got) {
			t.Fatalf("repeated %s projection changed guidance", test.kind)
		}
	}
}
