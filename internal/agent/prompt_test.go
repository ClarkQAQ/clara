package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"clara/ent/cloud/agentcontext"
	"clara/ent/cloud/message"
	"clara/internal/agent/prompts"
	"clara/internal/agentfs"
	"clara/internal/blob"
	"clara/internal/calendar"
	"clara/pkg/core/prompt"
	"clara/pkg/model"
)

type capturedPromptModel struct {
	Demo
	mu    sync.Mutex
	calls []model.Call
	reply func(context.Context, model.Call, int) (model.StreamResponse, error)
}

func (m *capturedPromptModel) Stream(ctx context.Context, call model.Call) (model.StreamResponse, error) {
	m.mu.Lock()
	m.calls = append(m.calls, call)
	step := len(m.calls)
	m.mu.Unlock()
	if m.reply != nil {
		return m.reply(ctx, call, step)
	}
	return m.Demo.Stream(ctx, call)
}

func promptLayerText(call model.Call, role model.MessageRole) string {
	var text strings.Builder
	for _, message := range call.Prompt {
		if message.Role != role {
			continue
		}
		for _, part := range message.Content {
			if value, ok := model.AsMessagePart[model.TextPart](part); ok {
				text.WriteString(value.Text)
				text.WriteByte('\n')
			}
		}
	}
	return text.String()
}

func availableTools(call model.Call) []model.Tool {
	if call.ScriptTools != nil {
		return call.ScriptTools
	}
	return call.Tools
}

func promptTool(call model.Call, name string) bool {
	return slices.ContainsFunc(availableTools(call), func(tool model.Tool) bool { return tool.GetName() == name })
}

func checkDirectTools(t *testing.T, call model.Call, want ...string) {
	t.Helper()
	got := make([]string, len(call.Tools))
	for i, item := range call.Tools {
		got[i] = item.GetName()
	}
	slices.Sort(got)
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Errorf("direct tools = %v, want %v", got, want)
	}
}

func requirePromptText(t *testing.T, layer string, texts ...string) {
	t.Helper()
	for _, text := range texts {
		if !strings.Contains(layer, text) {
			t.Errorf("missing %q in prompt layer", text)
		}
	}
}

func requireDeveloperPrefix(t *testing.T, call model.Call) string {
	t.Helper()
	if len(call.Prompt) == 0 || call.Prompt[0].Role != model.MessageRoleDeveloper || len(call.Prompt[0].Content) != 1 {
		t.Fatal("model request lacks a single leading developer instruction")
	}
	for _, message := range call.Prompt[1:] {
		if message.Role == model.MessageRoleDeveloper || message.Role == model.MessageRoleSystem {
			t.Fatalf("unexpected %s instruction after the first message", message.Role)
		}
	}
	text, ok := model.AsMessagePart[model.TextPart](call.Prompt[0].Content[0])
	if !ok || strings.TrimSpace(text.Text) == "" {
		t.Fatal("leading developer instruction has no text")
	}
	return text.Text
}

const memoryReviewInstruction = "Before finishing a substantial task"

func TestAgentAccountIdentityUsesLatestProfile(t *testing.T) {
	s := testService(t)
	ctx := t.Context()
	chat := ordinaryTest(t, s)
	j := job{account: "one", conversation: chat.ID, kind: "ordinary"}
	history := []model.Message{model.NewUserMessage("Hello")}
	initial, err := s.modelPrompt(ctx, j, codingRole, agentfs.DefaultCwd, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	_, window, err := initial.prepareWindow(history, prompt.Window{})
	if err != nil {
		t.Fatal(err)
	}
	const name = `林 "<one>"`
	if err := s.DB.Account.UpdateOneID("one").SetDisplayName(name).SetEmail("updated@test.local").Exec(ctx); err != nil {
		t.Fatal(err)
	}
	current, err := s.modelPrompt(ctx, j, codingRole, agentfs.DefaultCwd, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	messages, window, err := current.prepareWindow(history, window)
	if err != nil {
		t.Fatal(err)
	}
	policy := promptLayerText(model.Call{Prompt: messages}, model.MessageRoleDeveloper)
	requirePromptText(t, policy, `{"name":"林 \"\u003cone\u003e\"","email":"updated@test.local"}`)
	if strings.Count(policy, "## Identity\n") != 1 || strings.Contains(policy, "one@test.local") || strings.Contains(policy, "two@test.local") {
		t.Fatal("current prompt includes stale, duplicated or foreign identity")
	}
	data, err := window.Marshal()
	if err != nil || strings.Contains(string(data), "updated@test.local") {
		t.Fatalf("identity persisted in the prompt window: %v", err)
	}
	j.temporary, j.temporaryPersonalization = true, new(false)
	temporary, err := s.modelPrompt(ctx, j, codingRole, agentfs.DefaultCwd, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	request, _, err := temporary.prepareWindow(history, window)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(promptLayerText(model.Call{Prompt: request}, model.MessageRoleDeveloper), "updated@test.local") {
		t.Fatal("identity included with temporary personalization disabled")
	}
}

func TestAgentAccountTimezone(t *testing.T) {
	ctx := t.Context()
	s := testService(t)
	s.Calendar = calendar.New(s.DB)
	settings, err := s.Calendar.UpdateSettings(ctx, "one", 0, "America/Los_Angeles", false)
	if err != nil {
		t.Fatal(err)
	}
	chat := ordinaryTest(t, s)
	input := submitTest(t, s, chat.ID, "Check the time", "steer")
	instant := time.Date(2026, time.July, 1, 1, 0, 0, 0, time.UTC)
	if err := s.DB.Message.Update().Where(message.KeyEQ(input.MessageID)).SetCreatedAt(instant.UnixMilli()).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	language := &capturedPromptModel{reply: func(ctx context.Context, call model.Call, step int) (model.StreamResponse, error) {
		user := promptLayerText(call, model.MessageRoleUser)
		switch step {
		case 1:
			requirePromptText(t, user, "<timezone>America/Los_Angeles</timezone>", "timestamp=2026-06-30T18:00:00-07:00")
			requirePromptText(t, promptLayerText(call, model.MessageRoleDeveloper), "latest current_date and timezone from environment_context")
			return calendarFixtureCall("exec_command", `{"cmd":"date -d '2026-07-01T01:00:00Z' -Iseconds; date -u -d '2026-07-01T01:00:00Z' -Iseconds"}`), nil
		case 2:
			requirePromptText(t, memoryToolResult(t, call, "exec_command"), "2026-06-30T18:00:00-0700", "2026-07-01T01:00:00+0000")
			if _, err := s.Calendar.UpdateSettings(ctx, "one", settings.Version, "Asia/Shanghai", false); err != nil {
				return nil, err
			}
			return calendarFixtureCall(calendarListToolName, `{"scope":"tasks"}`), nil
		case 3:
			requirePromptText(t, user, "<timezone>America/Los_Angeles</timezone>", "timestamp=2026-06-30T18:00:00-07:00")
			requirePromptText(t, memoryToolResult(t, call, calendarListToolName), `"timezone":"Asia/Shanghai"`)
			return residentTextStream("Checked"), nil
		default:
			requirePromptText(t, user, "<timezone>Asia/Shanghai</timezone>", "timestamp=2026-06-30T18:00:00-07:00")
			return residentTextStream("Updated"), nil
		}
	}}
	s.Model = language
	if err := s.run(ctx, nextJob(t, s, chat.ID)); err != nil {
		t.Fatal(err)
	}
	submitTest(t, s, chat.ID, "Check the time again", "steer")
	if err := s.run(ctx, nextJob(t, s, chat.ID)); err != nil {
		t.Fatal(err)
	}
	if len(language.calls) != 4 {
		t.Fatalf("got %d model calls, want 4", len(language.calls))
	}
	for i := 1; i < len(language.calls); i++ {
		requireStableRequestPrefix(t, language.calls[i-1], language.calls[i])
	}
}

func TestTickPromptTimezone(t *testing.T) {
	zone, err := time.LoadLocation("America/Los_Angeles")
	if err != nil {
		t.Fatal(err)
	}
	input := tickResidentInput{
		StartedAt:  time.Date(2026, time.July, 1, 1, 0, 0, 0, time.UTC).UnixMilli(),
		BaselineAt: time.Date(2026, time.January, 1, 1, 0, 0, 0, time.UTC).UnixMilli(),
	}
	instruction, err := renderTickPrompt(input, nil, zone)
	if err != nil {
		t.Fatal(err)
	}
	requirePromptText(t, instruction, "2026-06-30T18:00:00-07:00", "2025-12-31T17:00:00-08:00")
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
			service := testService(t)
			c, err := service.Create(ctx, "one", title, test.resident)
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
				if err := service.SetPlanMode(ctx, "one", c.ID, true); err != nil {
					t.Fatal(err)
				}
			}
			submitTest(t, service, c.ID, "user-input-marker", "steer")
			language := &capturedPromptModel{}
			service.Model = language
			j := nextJob(t, service, c.ID)
			if test.resident {
				err = service.execute(ctx, j, service.Clara.stream, service.Clara.checkReply)
			} else {
				err = service.run(ctx, j)
			}
			if err != nil || len(language.calls) == 0 {
				t.Fatalf("no model request: %v", err)
			}
			call := language.calls[0]
			if len(call.Prompt) < 3 || call.Prompt[1].Role != model.MessageRoleUser {
				t.Fatal("model request lost the framework layer ordering")
			}
			policy := requireDeveloperPrefix(t, call)
			context := promptLayerText(call, model.MessageRoleUser)
			requirePromptText(t, policy, "# File search", "# Directory instructions", emojiPolicy)
			requirePromptText(t, policy, "ffmpeg, ffprobe")
			requirePromptText(t, policy, `{"name":"one","email":"one@test.local"}`)
			if !test.resident {
				requirePromptText(t, policy, "clara-ui", "clara-html", "append a draft", "inline CSS and JavaScript")
			} else if strings.Contains(policy, "clara-ui") || strings.Contains(policy, "clara-html") {
				t.Fatal("interactive reply instructions leaked into personal Agent chat")
			}
			if test.resident {
				requirePromptText(t, policy, prompts.MustRender("face-expression-policy", nil))
				if !promptTool(call, faceExpressionToolName) {
					t.Fatal("personal Agent lacks Face tool")
				}
			} else if promptTool(call, faceExpressionToolName) || strings.Contains(policy, "<face_expression>") {
				t.Fatal("ordinary conversation received the Face tool or policy")
			}
			ownRules, otherRules := accountRules, claraRules
			if test.resident {
				ownRules, otherRules = claraRules, accountRules
			}
			requirePromptText(t, context, ownRules, "<cwd>local:///mnt</cwd>", "<current_date>", "<timezone>",
				`- "local-test" (source: local:///mnt/testing/local-test/SKILL.md)`,
				`- "second-test" (source: local:///mnt/testing/second-test/SKILL.md)`,
				"user-input-marker")
			for _, unwanted := range []string{"other-account-rule", "lazy-skill-body", otherRules, "/mnt/skills", "/mnt/stickers"} {
				if strings.Contains(context, unwanted) || strings.Contains(policy, unwanted) {
					t.Errorf("unexpected prompt content %q", unwanted)
				}
			}
			child, err := service.modelPrompt(ctx, j, researcherRole, agentfs.DefaultCwd, nil, nil)
			if err != nil {
				t.Fatal(err)
			}
			if strings.Contains(child.base, "one@test.local") {
				t.Fatal("read-only child received account identity")
			}
			if slices.ContainsFunc(child.fragments, func(f prompt.Fragment) bool { return f.Kind == "interactive_replies" }) {
				t.Fatal("child received interactive reply instructions")
			}
			if slices.ContainsFunc(child.fragments, func(f prompt.Fragment) bool { return f.Kind == "local_commands" }) {
				t.Fatal("child without shell access received a local command list")
			}
			if !slices.ContainsFunc(child.fragments, func(f prompt.Fragment) bool { return f.Text == longInstructions+ownRules }) ||
				slices.ContainsFunc(child.fragments, func(f prompt.Fragment) bool { return f.Text == longInstructions+otherRules }) {
				t.Fatal("researcher did not inherit the parent run's account instructions")
			}
			if strings.Contains(policy, ownRules) || strings.Contains(policy, memory) {
				t.Fatal("account-controlled content was promoted to developer policy")
			}
			requirePromptText(t, context, "# MEMORY.md", memory)
			requirePromptText(t, policy, "Long-term memory consists of Markdown documents in ordinary folders",
				"Use search", "up to 12 matches per page", "Omit query to browse",
				"next_cursor as cursor with the same path", "type and query")
			if !promptTool(call, "search") || !promptTool(call, "stat") || promptTool(call, "memory_index") || promptTool(call, "memory_search") || promptTool(call, "read_skill") {
				t.Fatal("agent did not switch to common file tools")
			}
			if test.plan {
				requirePromptText(t, policy, "# Plan Mode", "# Structured questions", "The chat interface displays approval controls",
					"# Delegation", "Current mode: plan", "go-bash", "device://ID/path")
				for _, name := range []string{"exec_command", "edit", "write", "spawn_agent", "update_plan", "pwd"} {
					if !promptTool(call, name) {
						t.Errorf("missing tool %q from the full catalog", name)
					}
				}
				for _, disabled := range []string{"# Anchored file edits", "# Coding workflow", "Shell and file mutations are unavailable", memoryReviewInstruction, "prefer file_send"} {
					if strings.Contains(policy, disabled) {
						t.Errorf("misleading Plan Mode guidance: %s", disabled)
					}
				}
			} else {
				requirePromptText(t, policy, "# Anchored file edits", "# Execution checklist", "# Delegation", "go-bash", "{\"cmd\":", "local:///mnt/main.go")
				requirePromptText(t, policy, memoryReviewInstruction, "Keep one-off details in chat history",
					"apply the change to the relevant memory file before confirming it", "Save project rules, decisions, and reusable knowledge in topical Markdown files in the appropriate working folder",
					"first call search with type=", "Use read with anchored=true", "then edit it in place", "If no existing document fits, use write with a descriptive filename",
					"project-name.md", "read the latest version and merge your change")
				if strings.Contains(policy, "write_stdin") || !promptTool(call, "exec_command") {
					t.Fatal("Clara Cloud command guidance does not match its tools")
				}
				if !promptTool(call, "read") || !promptTool(call, "edit") || !promptTool(call, "write") {
					t.Fatal("writable Agent lacks the tools to maintain memory")
				}
			}
			if test.resident {
				residentMessageFormat := prompts.MustRender("resident-message-format", nil)
				residentQuoteInstructions := prompts.MustRender("resident-quote", nil)
				residentReceipts := prompts.MustRender("resident-delivery-receipt", nil)
				residentCompletion := prompts.MustRender("resident-reply-completion", nil)
				requirePromptText(t, policy, "resident personal assistant", "conversation companion", "Only messages sent with message_send reach the user")
				requirePromptText(t, policy, residentMessageFormat, "channel_list", "manage_conversations", "device://ID/path",
					"Omit reply_to by default", "If the user explicitly asks you to quote", "exact #ID on the destination channel",
					"find it with message_search on that channel", `"text":"Got it","reply_to":"#42"`,
					residentReceipts, "pending or sending", "delivered receipt confirms delivery", "quote_unavailable", "separate ordinary message",
					residentCompletion, "end normally with an empty final response", "honor the request without an acknowledgement or reaction",
					"a tool to skip the reply is offered", "pass the exact message_id from that input's header", "use the tool alone as your last action",
					"message_send({\"channel\":\"web\",\"text\":\"Hi there!\"})",
					"pending_questions", "pending_plan blocks the queue", "revise_plan", "queue_action=steer",
					"Treat delegation results as internal events", "send it with message_send")
				if strings.Contains(policy, "finish_silently") || promptTool(call, "finish_silently") {
					t.Fatal("resident prompt exposed the retired finish tool")
				}
				if strings.Contains(policy, skipReplyToolName) {
					t.Fatal("resident prompt advertised the skip tool by name independently of the tool list")
				}
				if strings.Contains(policy, "Web already shows the callback card") {
					t.Fatal("resident prompt assumes the user can see delegation callbacks")
				}
				requirePromptText(t, policy, `Your current name as the personal Agent is "Prompt {{.TitleIsData}} \"quote\"".`)
				if strings.Contains(context, promptJSON(title)) {
					t.Fatal("personal Agent name was duplicated in user context")
				}
				for _, absent := range []string{prompt.Default("base"), "# Coding workflow", "# Long-running goal", "# Plan Mode", "<collaboration_mode>", "/files/<id>/", "prefer file_send"} {
					if strings.Contains(policy, absent) {
						t.Errorf("resident prompt included ordinary Agent policy %q", absent)
					}
				}
				for _, required := range []string{"message_send", "inbox_read", skipReplyToolName, messageReactionTool, "manage_conversations", "get_plan", "update_plan"} {
					if !promptTool(call, required) {
						t.Errorf("resident prompt lacks tool %q", required)
					}
				}
				for _, absent := range []string{"request_user_input", "get_goal", "update_goal", "file_send"} {
					if promptTool(call, absent) {
						t.Errorf("resident prompt exposed ordinary Agent tool %q", absent)
					}
				}
				for _, item := range call.Tools {
					switch item.GetName() {
					case "manage_conversations":
						requirePromptText(t, item.(model.FunctionTool).Description, "pending_questions", "can_answer",
							"pending_plan", "approve_plan", "revise_plan", "discard_plan", "resume_plan", "queue_action=steer")
					case "message_send":
						function := item.(model.FunctionTool)
						requirePromptText(t, function.Description, residentMessageFormat, emojiPolicy, residentQuoteInstructions, residentReceipts, residentCompletion)
						if strings.Contains(function.Description, "finish_silently") || strings.Contains(function.Description, skipReplyToolName) ||
							strings.Contains(function.Description, "tool to skip the reply") {
							t.Fatal("message_send advertised an extra tool to finish the turn")
						}
						properties, _ := function.InputSchema["properties"].(map[string]any)
						reply, _ := properties["reply_to"].(map[string]any)
						required, _ := function.InputSchema["required"].([]any)
						if reply["type"] != "string" || !slices.Contains(required, any("channel")) || slices.Contains(required, any("reply_to")) {
							t.Fatalf("message_send reply_to must be an optional string: %+v", function.InputSchema)
						}
						attachments, _ := properties["attachments"].(map[string]any)
						item, _ := attachments["items"].(map[string]any)
						fields, _ := item["properties"].(map[string]any)
						kind, _ := fields["type"].(map[string]any)
						kinds, _ := kind["enum"].([]any)
						if attachments["type"] != "array" || item["type"] != "object" || fields["path"] == nil || slices.Contains(required, any("text")) ||
							!slices.Equal(kinds, []any{"file", "image", "sticker", "voice", "audio", "video"}) {
							t.Fatalf("message_send attachment schema = %+v", function.InputSchema)
						}
					case skipReplyToolName:
						function := item.(model.FunctionTool)
						requirePromptText(t, function.Description, "latest incoming Web or channel message", "exact message_id from the incoming message header",
							"without an acknowledgement or reaction", "call this tool alone as your last action")
						properties, _ := function.InputSchema["properties"].(map[string]any)
						messageID, _ := properties["message_id"].(map[string]any)
						required, _ := function.InputSchema["required"].([]any)
						if messageID["type"] != "string" || !slices.Equal(required, []any{"message_id"}) {
							t.Fatalf("skip_reply must require the message ID: %+v", function.InputSchema)
						}
					}
				}
				if len(language.calls) < 2 {
					t.Fatal("the model did not continue after sending its reply")
				}
				for _, afterReply := range language.calls[1:] {
					if !promptTool(afterReply, skipReplyToolName) {
						t.Fatal("skip_reply definition changed after a visible reply")
					}
				}
			} else {
				if strings.Contains(policy, "Your current name as the personal Agent") {
					t.Fatal("conversation Agent received personal Agent identity")
				}
				if !strings.HasPrefix(policy, prompt.Default("base")) {
					t.Fatal("ordinary Agent lost the full Clara Code base")
				}
				if strings.Contains(policy, "message_send") || strings.Contains(policy, "finish_silently") || promptTool(call, "inbox_read") ||
					promptTool(call, "message_send") || promptTool(call, skipReplyToolName) || promptTool(call, messageReactionTool) || promptTool(call, "finish_silently") {
					t.Fatal("resident-only context or tools leaked to a regular Agent")
				}
				if promptTool(call, "get_goal") || promptTool(call, "update_goal") {
					t.Fatal("legacy goal leaked into the ordinary Agent request")
				}
				requirePromptText(t, policy, "/files/<id>/<filename>", "exact libfile_ ID", "Never invent IDs", "%20", "Keep web URLs unchanged")
				if !test.plan {
					requirePromptText(t, policy, "# Coding workflow", "prefer file_send", "Reuse the exact Markdown link")
				}
			}
			working, err := workingContext(ctx, service.DB.Client, c.ID)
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

func TestFFmpegCommandListIsAppendOnly(t *testing.T) {
	s := testService(t)
	for _, test := range []struct {
		kind string
		role agentRole
	}{
		{"ordinary", codingRole},
		{"ordinary", generalRole},
		{"clara", residentRole},
	} {
		chat, err := s.Create(t.Context(), "one", "Media", test.kind == "clara")
		if err != nil {
			t.Fatal(err)
		}
		j := job{account: "one", conversation: chat.ID, kind: test.kind}
		var window prompt.Window
		var history []model.Message
		var previous model.Call
		states := []bool{true, false, false, true}
		for i, enabled := range states {
			s.FFmpegEnabled = enabled
			_, shell := s.shellWorkspace(j, agentfs.DefaultCwd, false)
			p, err := s.modelPrompt(t.Context(), j, test.role, agentfs.DefaultCwd, shell, nil)
			if err != nil {
				t.Fatal(err)
			}
			history = append(history, model.NewUserMessage("Inspect the workspace"))
			messages, next, err := p.prepareWindow(history, window)
			if err != nil {
				t.Fatal(err)
			}
			call := model.Call{Prompt: messages}
			if i > 0 {
				requireStableRequestPrefix(t, previous, call)
			}
			policy := promptLayerText(model.Call{Prompt: messages[len(previous.Prompt):]}, model.MessageRoleDeveloper)
			if i > 0 && enabled == states[i-1] {
				if strings.Contains(policy, "local_commands") {
					t.Errorf("%s repeated unchanged command availability", test.role)
				}
			} else if strings.Count(policy, "Local go-bash commands include") != 1 ||
				strings.Contains(policy, "ffmpeg") != enabled || strings.Contains(policy, "ffprobe") != enabled {
				t.Errorf("%s appended incorrect commands with FFmpeg enabled = %t", test.role, enabled)
			}
			previous, window = call, next
		}
	}
}

func TestResidentReplyReminderHandlesIntentionalSilence(t *testing.T) {
	reminder := prompts.MustRender("reply-reminder", replyReminderPrompt{MessageID: "#42", ChannelID: "web"})
	requirePromptText(t, reminder, `for input "#42" from channel "web"`, "call message_send now with the user-facing answer",
		"If silence was intentional and a tool to skip the reply is offered", "pass this input's exact message_id",
		"For intentional silence when the tool is unavailable, end normally with an empty final response")
	if strings.Contains(reminder, "finish_silently") || strings.Contains(reminder, skipReplyToolName) {
		t.Fatal("delivery reminder named a finish tool independently of the tool list")
	}
}

func TestClaraPromptDropsSharedInstructionsFromSavedWindow(t *testing.T) {
	ctx := t.Context()
	service := testService(t)
	const formerRules = "legacy-shared-instructions"
	if err := service.Blobs.Scope(blob.Instructions).Write(ctx, "one", blob.InstructionsPath, []byte(formerRules), 0600, false, true); err != nil {
		t.Fatal(err)
	}
	resident, err := service.Clara.Ensure(ctx, "one")
	if err != nil {
		t.Fatal(err)
	}
	j := job{account: "one", conversation: resident.ID, kind: "clara"}
	tools, cwd := service.assembleTools(j)
	current, err := service.modelPrompt(ctx, j, residentRole, cwd(), tools, nil)
	if err != nil {
		t.Fatal(err)
	}
	legacy := slices.Clone(current.fragments)
	for i, fragment := range legacy {
		if fragment.Kind == "permissions_instructions" {
			legacy[i].Text = strings.Replace(fragment.Text, "the personal Agent's account-level instructions", "global instructions", 1)
		}
	}
	legacy = append(legacy, requestContext("workspace_instructions", "local://"+agentfs.InstructionsPath, "local:///mnt", formerRules))
	memory := memoryChange{Digest: "retained", Text: "retained-memory-marker"}
	history := []model.Message{model.NewUserMessage("old-input"), model.NewUserMessage("latest-input")}
	_, window, err := (prompt.Window{}).Prepare(history[:1], legacy)
	if err != nil {
		t.Fatal(err)
	}
	_, window, err = window.Prepare(history, append(legacy, memory.fragment()))
	if err != nil {
		t.Fatal(err)
	}
	prepared, err := current.prepare(ctx, Demo{}, history, window, false)
	if err != nil {
		t.Fatal(err)
	}
	call := model.Call{Prompt: prepared.Messages}
	policy := promptLayerText(call, model.MessageRoleDeveloper)
	if strings.Count(policy, current.base) != 1 || strings.Contains(string(prepared.ContextState), "resident personal assistant") {
		t.Fatal("Clara's base was duplicated or saved in the prompt window")
	}
	text := promptLayerText(call, model.MessageRoleUser)
	if strings.Contains(text, formerRules) || strings.Contains(string(prepared.ContextState), formerRules) {
		t.Fatal("Clara's saved prompt window replayed the former shared instructions")
	}
	if !strings.Contains(text, "old-input\nretained-memory-marker\nlatest-input") {
		t.Fatalf("saved memory lost its input anchor: %q", text)
	}
}

func TestAgentPromptWindowAppendsModeAfterCapabilityRefresh(t *testing.T) {
	ctx := context.Background()
	service := testService(t)
	c, err := service.Create(ctx, "one", "Context window", false)
	if err != nil {
		t.Fatal(err)
	}
	submitTest(t, service, c.ID, "first-run-marker", "steer")
	language := &capturedPromptModel{reply: func(_ context.Context, _ model.Call, step int) (model.StreamResponse, error) {
		if step == 1 {
			return residentPartsStream(
				model.StreamPart{Type: model.StreamPartTypeToolCall, ID: "update-plan-1", ToolCallName: "update_plan", ToolCallInput: "{\"plan\":[{\"step\":\"checklist-marker\",\"status\":\"in_progress\"}]}"},
				model.StreamPart{Type: model.StreamPartTypeFinish, FinishReason: model.FinishReasonToolCalls},
			), nil
		}
		return residentTextStream("completed fixture"), nil
	}}
	service.Model = language
	if err := service.run(ctx, nextJob(t, service, c.ID)); err != nil {
		t.Fatal(err)
	}
	if len(language.calls) != 2 {
		t.Fatalf("expected two requests, got %d", len(language.calls))
	}
	second := language.calls[1]
	if requireDeveloperPrefix(t, language.calls[0]) != requireDeveloperPrefix(t, second) {
		t.Fatal("a checklist update changed the leading developer message")
	}
	promptText := promptLayerText(second, model.MessageRoleUser)
	if strings.Count(promptText, "<environment_context>") != 1 {
		t.Fatal("unchanged environment was duplicated")
	}
	resultAt, contextAt := -1, -1
	for i, message := range second.Prompt {
		if message.Role == model.MessageRoleTool {
			resultAt = i
		}
		if message.Role == model.MessageRoleUser {
			text := promptLayerText(model.Call{Prompt: []model.Message{message}}, model.MessageRoleUser)
			if strings.Contains(text, "<execution_plan>") && strings.Contains(text, "checklist-marker") {
				contextAt = i
			}
		}
	}
	if resultAt < 0 || contextAt <= resultAt {
		t.Fatal("updated checklist was missing or inserted before the tool result")
	}
	working, err := workingContext(ctx, service.DB.Client, c.ID)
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
	fragments := append(slices.Clone(oldWindow.Snapshot), developerPolicy("face_expression", prompts.MustRender("face-expression-policy", nil)))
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
	submitTest(t, service, c.ID, "resumed-run-marker", "steer")
	if err := service.run(ctx, nextJob(t, service, c.ID)); err != nil {
		t.Fatal(err)
	}
	if len(language.calls) != 3 {
		t.Fatalf("expected a resumed execution request, got %d calls", len(language.calls))
	}
	resumed := language.calls[2]
	if strings.Contains(promptLayerText(resumed, model.MessageRoleDeveloper), "<face_expression>") || promptTool(resumed, faceExpressionToolName) {
		t.Fatal("the saved prompt window restored the obsolete Face capability")
	}
	requirePromptText(t, promptLayerText(resumed, model.MessageRoleUser), "first-run-marker", "resumed-run-marker")
	if err := service.SetPlanMode(ctx, "one", c.ID, true); err != nil {
		t.Fatal(err)
	}
	submitTest(t, service, c.ID, "second-run-marker", "steer")
	if err := service.run(ctx, nextJob(t, service, c.ID)); err != nil {
		t.Fatal(err)
	}
	if len(language.calls) != 4 {
		t.Fatalf("expected a Plan Mode request, got %d calls", len(language.calls))
	}
	plan := language.calls[3]
	requireStableRequestPrefix(t, resumed, plan)
	policy := promptLayerText(model.Call{Prompt: plan.Prompt[len(resumed.Prompt):]}, model.MessageRoleDeveloper)
	requirePromptText(t, policy, "# Plan Mode", "Current mode: plan")
	if strings.Contains(policy, "Current mode: execute") || strings.Contains(policy, "# Coding workflow") {
		t.Fatal("new Plan Mode instructions include execution guidance")
	}
	requirePromptText(t, promptLayerText(plan, model.MessageRoleUser), "first-run-marker", "second-run-marker")
}

func TestAgentModelDropsLegacyHostMessagesAndRecoversPromptWindow(t *testing.T) {
	ctx := context.Background()
	service := testService(t)
	c, err := service.Create(ctx, "one", "Legacy context", false)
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
	submitTest(t, service, c.ID, "next input", "steer")
	language := &capturedPromptModel{}
	service.Model = language
	if err := service.run(ctx, nextJob(t, service, c.ID)); err != nil {
		t.Fatal(err)
	}
	if len(language.calls) != 1 {
		t.Fatalf("expected recovered model request, got %d calls", len(language.calls))
	}
	wire, err := json.Marshal(language.calls[0].Prompt)
	if err != nil {
		t.Fatal(err)
	}
	working, err := workingContext(ctx, service.DB.Client, c.ID)
	if err != nil {
		t.Fatal(err)
	}
	history = working.History
	for _, output := range []string{string(wire), string(history)} {
		requirePromptText(t, output, "keep-legacy-user")
		for _, stale := range []string{"legacy-system", "legacy-developer", "legacy-request-only-context"} {
			if strings.Contains(output, stale) {
				t.Errorf("legacy host message %q was replayed", stale)
			}
		}
	}
}

func TestResearcherReceivesFrameworkWithReadOnlyTools(t *testing.T) {
	ctx := context.Background()
	service := testService(t)
	c, err := service.Create(ctx, "one", "Delegation", false)
	if err != nil {
		t.Fatal(err)
	}
	submitTest(t, service, c.ID, "parent-input-marker", "steer")
	language := &capturedPromptModel{reply: func(_ context.Context, _ model.Call, step int) (model.StreamResponse, error) {
		if step == 1 {
			return residentPartsStream(
				model.StreamPart{Type: model.StreamPartTypeToolCall, ID: "prompt-child", ToolCallName: "subagent_task", ToolCallInput: "{\"task_name\":\"research_prompt\",\"role\":\"researcher\",\"message\":\"child-assignment-marker\"}"},
				model.StreamPart{Type: model.StreamPartTypeFinish, FinishReason: model.FinishReasonToolCalls},
			), nil
		}
		return residentTextStream("checked fixture"), nil
	}}
	service.Model = language
	if err := service.run(ctx, nextJob(t, service, c.ID)); err != nil {
		t.Fatal(err)
	}
	if len(language.calls) != 3 {
		t.Fatalf("expected parent, researcher and parent requests, got %d", len(language.calls))
	}
	child := language.calls[1]
	policy := requireDeveloperPrefix(t, child)
	requirePromptText(t, policy, prompt.Default("base"), "temporary read-only researcher")
	requirePromptText(t, policy, "# File search", "# Directory instructions", "read-only filesystem access",
		"Long-term memory consists of Markdown documents in ordinary folders", "Use search", "next_cursor as cursor")
	requirePromptText(t, promptLayerText(child, model.MessageRoleUser), "child-assignment-marker")
	if strings.Contains(policy, memoryReviewInstruction) || !promptTool(child, "search") || !promptTool(child, "list") {
		t.Fatal("researcher lacks read-only memory access or received maintenance instructions")
	}
	for _, absent := range []string{"edit", "write", "exec_command", "message_send", skipReplyToolName, "spawn_agent", "update_goal", faceExpressionToolName, "finish_silently"} {
		if promptTool(child, absent) {
			t.Errorf("researcher request advertised %s", absent)
		}
	}
	if strings.Contains(policy, "<face_expression>") {
		t.Fatal("researcher received Face guidance without its tool")
	}
}

type promptBudgetModel struct {
	capturedPromptModel
	window     int64
	summary    bool
	sawMemory  bool
	sawPending bool
}

func (m *promptBudgetModel) ModelLimits() (int64, int64, []string) {
	return m.window, 100, []string{"text"}
}

func (m *promptBudgetModel) Generate(_ context.Context, call model.Call) (*model.Response, error) {
	m.summary = strings.Contains(promptLayerText(call, model.MessageRoleAssistant), "old-context-marker")
	user := promptLayerText(call, model.MessageRoleUser)
	m.sawMemory = strings.Contains(user, "obsolete-memory-marker")
	m.sawPending = strings.Contains(user, "current input marker")
	return demoText("compressed handoff"), nil
}

func TestAgentPromptBudgetIncludesFrameworkAndHostContext(t *testing.T) {
	ctx := context.Background()
	service := testService(t)
	c, err := service.Create(ctx, "one", "Prompt budget", false)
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
	writeTestMemory(t, service, "obsolete-memory-marker")
	oldMemory, err := service.readMemoryChange(ctx, job{account: "one"}, &checkpoint{})
	if err != nil || oldMemory == nil {
		t.Fatalf("old memory: %+v, %v", oldMemory, err)
	}
	j := job{account: "one", conversation: c.ID}
	tools, _ := service.assembleTools(j)
	assembled, err := service.modelPrompt(ctx, j, codingRole, "", tools, nil)
	if err != nil {
		t.Fatal(err)
	}
	_, previous, err := (prompt.Window{}).Prepare(old, append(assembled.fragments, oldMemory.fragment()))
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
	writeTestMemory(t, service, "")
	// The original transcript fits on its own. The host layers trigger compaction.
	language := &promptBudgetModel{window: 42000}
	service.Model = language
	submitTest(t, service, c.ID, "current input marker", "steer")
	if err := service.run(ctx, nextJob(t, service, c.ID)); err != nil {
		t.Fatal(err)
	}
	if !language.summary || language.sawMemory || language.sawPending || len(language.calls) != 1 {
		t.Fatalf("unexpected compacted request: summary=%v, stale memory=%v, pending input=%v, requests=%d", language.summary, language.sawMemory, language.sawPending, len(language.calls))
	}
	call := language.calls[0]
	requirePromptText(t, promptLayerText(call, model.MessageRoleDeveloper), prompt.Default("base"), "# Coding workflow")
	requirePromptText(t, promptLayerText(call, model.MessageRoleUser), "account-instruction-marker", "compressed handoff", "current input marker")
	requireMemoryImmediatelyBefore(t, call, "MEMORY.md is now empty", "current input marker")
	working, err := workingContext(ctx, service.DB.Client, c.ID)
	if err != nil {
		t.Fatal(err)
	}
	history = working.History
	durable := string(history)
	requirePromptText(t, durable, "compressed handoff", "current input marker")
	if strings.Index(durable, "compressed handoff") > strings.Index(durable, "current input marker") {
		t.Fatal("pending input was placed before the handoff")
	}
	if strings.Contains(durable, "account-instruction-marker") || strings.Contains(durable, "old-context-marker") || strings.Contains(durable, "# Coding workflow") {
		t.Fatal("compaction persisted request-only context or retained the old transcript")
	}
}

func requireStableRequestPrefix(t *testing.T, before, after model.Call) {
	t.Helper()
	encode := func(value any) string {
		t.Helper()
		raw, err := json.Marshal(value)
		if err != nil {
			t.Fatal(err)
		}
		return string(raw)
	}
	if encode(before.Tools) != encode(after.Tools) {
		t.Fatal("mode switch changed model tool definitions")
	}
	if len(after.Prompt) < len(before.Prompt) {
		t.Fatal("mode switch shortened the prompt")
	}
	for i, message := range before.Prompt {
		if encode(message) != encode(after.Prompt[i]) {
			t.Fatalf("mode switch changed message %d in the existing prompt", i)
		}
	}
}

func TestModeJournalAcrossApprovalAndMemoryChanges(t *testing.T) {
	ctx := t.Context()
	s := testService(t)
	chat := ordinaryTest(t, s)
	language := &capturedPromptModel{}
	s.Model = language
	run := func() {
		t.Helper()
		if err := s.run(ctx, nextJob(t, s, chat.ID)); err != nil {
			t.Fatal(err)
		}
	}
	input := func(text string) string {
		t.Helper()
		submission := submitTest(t, s, chat.ID, text, "steer")
		run()
		return answerMessageKey(submission.TurnID)
	}
	input("initial execution")
	if err := s.SetPlanMode(ctx, "one", chat.ID, true); err != nil {
		t.Fatal(err)
	}
	first := len(language.calls)
	submitTest(t, s, chat.ID, "first planned input", "steer")
	j := nextJob(t, s, chat.ID)
	state, err := s.begin(ctx, j)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.receive(ctx, j, state); err != nil {
		t.Fatal(err)
	}
	writeTestMemory(t, s, "next memory version")
	submitTest(t, s, chat.ID, "later steering input", "steer")
	if err := s.run(ctx, j); err != nil {
		t.Fatal(err)
	}
	call := language.calls[first]
	requireMemoryImmediatelyBefore(t, call, "next memory version", "later steering input")
	firstInput := slices.IndexFunc(call.Prompt, func(message model.Message) bool {
		return strings.Contains(promptLayerText(model.Call{Prompt: []model.Message{message}}, model.MessageRoleUser), "first planned input")
	})
	if firstInput < 0 || !strings.Contains(promptLayerText(model.Call{Prompt: call.Prompt[:firstInput]}, model.MessageRoleDeveloper), "Current mode: plan") {
		t.Fatal("mode change missing before the first input in a batch")
	}
	proposal := input("PLAN_TEST")
	if _, err := s.ApprovePlan(ctx, "one", chat.ID, proposal, nil); err != nil {
		t.Fatal(err)
	}
	run()
	if err := s.SetPlanMode(ctx, "one", chat.ID, true); err != nil {
		t.Fatal(err)
	}
	input("plan another change")
	if err := s.SetPlanMode(ctx, "one", chat.ID, false); err != nil {
		t.Fatal(err)
	}
	input("back to execution")
	for i := 1; i < len(language.calls); i++ {
		requireStableRequestPrefix(t, language.calls[i-1], language.calls[i])
	}
	policy := promptLayerText(language.calls[len(language.calls)-1], model.MessageRoleDeveloper)
	if strings.Count(policy, "Current mode: execute") != 3 || strings.Count(policy, "Current mode: plan") != 2 ||
		strings.Count(policy, "<approved_plan_workflow>") != 1 || strings.Count(policy, prompt.Default("base")) != 1 {
		t.Fatal("mode journal omitted or repeated a transition")
	}
}

func TestModeSwitchPreservesRelayRequestPrefix(t *testing.T) {
	for _, protocol := range []string{"responses", "completions"} {
		t.Run(protocol, func(t *testing.T) {
			ctx := t.Context()
			s := testService(t)
			chat := ordinaryTest(t, s)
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
				writeImageViewFixtureResponse(t, w, protocol == "completions", nil)
			}))
			t.Cleanup(upstream.Close)
			useTestModelRelay(t, s, upstream.URL, protocol)
			var previous request
			modes := []bool{false, true, true, false, true}
			for i, plan := range modes {
				if err := s.SetPlanMode(ctx, "one", chat.ID, plan); err != nil {
					t.Fatal(err)
				}
				submitTest(t, s, chat.ID, strings.Repeat("check", i+1), "steer")
				if err := s.run(ctx, nextJob(t, s, chat.ID)); err != nil {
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
