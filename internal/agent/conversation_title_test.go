package agent

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"log/slog"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"clara-code/pkg/model"
)

const (
	titleTestTool  = "set_conversation_title"
	titleTestReply = "首轮回复正文。"
)

type conversationTitleTestModel struct {
	Demo
	generate func(context.Context, model.Call) (*model.Response, error)
}

func (m conversationTitleTestModel) Generate(ctx context.Context, call model.Call) (*model.Response, error) {
	return m.generate(ctx, call)
}

func (conversationTitleTestModel) Stream(context.Context, model.Call) (model.StreamResponse, error) {
	return residentTextStream(titleTestReply), nil
}

func titleTestResponse(input string) *model.Response {
	return &model.Response{
		Content: model.ResponseContent{model.ToolCallContent{
			ToolCallID: "title", ToolName: titleTestTool, Input: input,
		}},
		FinishReason: model.FinishReasonToolCalls,
	}
}

func TestDemoGeneratesConversationTitle(t *testing.T) {
	title, _, err := generateConversationTitle(t.Context(), Demo{}, "high", "整理会议纪要", titleTestReply)
	if err != nil || title != "演示 · 整理会议纪要" {
		t.Fatalf("demo title=%q, error=%v", title, err)
	}
}

func TestGenerateConversationTitleRequiresValidToolInput(t *testing.T) {
	valid := model.ToolCallContent{ToolCallID: "title", ToolName: titleTestTool, Input: `{"title":"  短标题  "}`}
	cases := []struct {
		name    string
		content model.ResponseContent
		err     error
		want    string
	}{
		{name: "valid", content: model.ResponseContent{valid}, want: "短标题"},
		{name: "Unicode length limit", content: titleTestResponse(`{"title":"` + strings.Repeat("题", 36) + `"}`).Content, want: strings.Repeat("题", 36)},
		{name: "ignore free text", content: model.ResponseContent{model.TextContent{Text: "ignored"}, valid}, want: "短标题"},
		{name: "free text only", content: model.ResponseContent{model.TextContent{Text: "短标题"}}},
		{name: "different tool", content: model.ResponseContent{model.ToolCallContent{ToolName: "rename", Input: valid.Input}}},
		{name: "multiple calls", content: model.ResponseContent{valid, valid}},
		{name: "provider tool", content: model.ResponseContent{model.ToolCallContent{ToolName: titleTestTool, Input: valid.Input, ProviderExecuted: true}}},
		{name: "invalid tool call", content: model.ResponseContent{model.ToolCallContent{ToolName: titleTestTool, Input: valid.Input, Invalid: true}}},
		{name: "model error", err: errors.New("model unavailable")},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			language := conversationTitleTestModel{generate: func(context.Context, model.Call) (*model.Response, error) {
				if tc.err != nil {
					return nil, tc.err
				}
				return &model.Response{Content: tc.content, FinishReason: model.FinishReasonToolCalls}, nil
			}}
			title, _, err := generateConversationTitle(t.Context(), language, "", "用户问题", titleTestReply)
			if title != tc.want || (err == nil) != (tc.want != "") {
				t.Fatalf("title=%q, error=%v, want %q", title, err, tc.want)
			}
		})
	}

	for _, tc := range []struct{ name, input string }{
		{"malformed", `{"title":`},
		{"trailing value", `{"title":"标题"}{}`},
		{"missing", `{}`},
		{"non-string", `{"title":5}`},
		{"blank", `{"title":"  "}`},
		{"line break", `{"title":"一\n二"}`},
		{"line separator", `{"title":"一\u2028二"}`},
		{"control character", `{"title":"一\u0000二"}`},
		{"extra field", `{"title":"一","other":"二"}`},
		{"duplicate field", `{"title":"一","title":"二"}`},
		{"too long", `{"title":"` + strings.Repeat("长", 37) + `"}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			language := conversationTitleTestModel{generate: func(context.Context, model.Call) (*model.Response, error) {
				return titleTestResponse(tc.input), nil
			}}
			title, _, err := generateConversationTitle(t.Context(), language, "", "用户问题", titleTestReply)
			if title != "" || err == nil {
				t.Fatalf("accepted invalid title %q: %v", title, err)
			}
		})
	}
}

type titleTestCall struct {
	account, alias, effort string
	call                   model.Call
}

func titleTestResolver(calls chan<- titleTestCall, release <-chan struct{}, title string) func(context.Context, string, string, string) (model.LanguageModel, error) {
	return func(_ context.Context, account, alias, effort string) (model.LanguageModel, error) {
		return conversationTitleTestModel{generate: func(ctx context.Context, call model.Call) (*model.Response, error) {
			select {
			case calls <- titleTestCall{account: account, alias: alias, effort: effort, call: call}:
			case <-ctx.Done():
				return nil, ctx.Err()
			}
			select {
			case <-release:
				input, err := json.Marshal(map[string]string{"title": title})
				if err != nil {
					return nil, err
				}
				return titleTestResponse(string(input)), nil
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		}}, nil
	}
}

func startTitleTestWorker(t *testing.T, run func(context.Context)) {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() {
		defer close(done)
		run(ctx)
	}()
	t.Cleanup(func() {
		cancel()
		<-done
	})
}

func receiveTitleTestCall(t *testing.T, calls <-chan titleTestCall) titleTestCall {
	t.Helper()
	select {
	case got := <-calls:
		return got
	case <-time.After(5 * time.Second):
		t.Fatal("title model was not called")
		return titleTestCall{}
	}
}

func assertTitleTestPrompt(t *testing.T, got titleTestCall, alias, effort, input string) {
	t.Helper()
	if got.account != "one" {
		t.Fatalf("model resolved for account %q", got.account)
	}
	if got.alias != alias || got.effort != effort {
		t.Fatalf("resolved model=%q effort=%q, want %q %q", got.alias, got.effort, alias, effort)
	}
	options := got.call.ProviderOptions
	if options.ReasoningEffort == nil || string(*options.ReasoningEffort) != effort {
		t.Fatalf("title model call lost reasoning effort: %+v", options.ReasoningEffort)
	}
	choice := got.call.ToolChoice
	if choice == nil || *choice != model.ToolChoiceAuto {
		t.Fatalf("title tool choice=%v", choice)
	}
	if len(got.call.Tools) != 1 || got.call.Tools[0].GetName() != titleTestTool {
		t.Fatalf("title tools=%+v", got.call.Tools)
	}
	prompt := got.call.Prompt
	if len(prompt) != 2 || prompt[0].Role != model.MessageRoleSystem || prompt[1].Role != model.MessageRoleUser ||
		len(prompt[0].Content) != 1 || len(prompt[1].Content) != 1 {
		t.Fatalf("unexpected title prompt: %+v", prompt)
	}
	instructions, ok := model.AsMessagePart[model.TextPart](prompt[0].Content[0])
	if !ok || strings.TrimSpace(instructions.Text) == "" {
		t.Fatal("missing title instructions")
	}
	text, ok := model.AsMessagePart[model.TextPart](prompt[1].Content[0])
	if !ok {
		t.Fatal("title model did not receive a text input")
	}
	var body map[string]string
	if err := json.Unmarshal([]byte(text.Text), &body); err != nil {
		t.Fatalf("decode title input: %v", err)
	}
	if len(body) != 2 || body["user_message"] != input || body["assistant_reply"] != titleTestReply {
		t.Fatalf("unexpected title input: %+v", body)
	}
}

func titleTestWait(t *testing.T, read func(context.Context) (string, error), want string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()
	for {
		got, err := read(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if got == want {
			return
		}
		select {
		case <-ctx.Done():
			t.Fatalf("got %q, want %q", got, want)
		case <-ticker.C:
		}
	}
}

func TestConversationTitleRunsAfterCommittedFirstReply(t *testing.T) {
	ctx := t.Context()
	s := testService(t)
	calls := make(chan titleTestCall, 4)
	release := make(chan struct{})
	const generated = "首轮对话摘要"
	s.ResolveModel = titleTestResolver(calls, release, generated)
	chat, err := s.Create(ctx, "one", "", false)
	if err != nil {
		t.Fatal(err)
	}
	fallback := strings.Repeat("字", 36)
	input := fallback + "以及完整的首句\n第二行包含 \"引号\"。"
	first, err := s.Submit(ctx, "one", chat.ID, SubmitInput{
		Text:  fallback + "以及完整的首句\n编辑器展开的文本。",
		Draft: &input, Mode: "steer", Selection: &ModelSelection{Alias: "selected-model", Effort: "high"},
	})
	if err != nil {
		t.Fatal(err)
	}
	lookupTitle := func(ctx context.Context) (string, error) {
		value, err := s.Get(ctx, "one", chat.ID)
		return value.Title, err
	}
	if got, err := lookupTitle(ctx); err != nil || got != fallback {
		t.Fatalf("initial title=%q, error=%v", got, err)
	}

	startTitleTestWorker(t, s.Run)
	got := receiveTitleTestCall(t, calls)
	assertTitleTestPrompt(t, got, "selected-model", "high", input)
	var state, reply string
	err = s.DB.QueryRowContext(ctx, `SELECT t.state, m.body FROM turns t JOIN messages m
		ON m.turn_id=t.id AND m.role='assistant' WHERE t.id=?`, first.TurnID).Scan(&state, &reply)
	if err != nil || state != "completed" || reply != titleTestReply {
		t.Fatalf("title started before the first reply committed: state=%q reply=%q error=%v", state, reply, err)
	}
	if got, err := lookupTitle(ctx); err != nil || got != fallback {
		t.Fatalf("title during generation=%q, error=%v", got, err)
	}
	second := submitTest(t, s, chat.ID, "继续聊下一轮。", "steer")
	titleTestWait(t, func(ctx context.Context) (string, error) {
		var state string
		err := s.DB.QueryRowContext(ctx, "SELECT state FROM turns WHERE id=?", second.TurnID).Scan(&state)
		return state, err
	}, "completed")
	close(release)
	titleTestWait(t, lookupTitle, generated)

	var events, afterReply int
	err = s.DB.QueryRowContext(ctx, `SELECT count(*), coalesce(sum(sequence >
		(SELECT max(sequence) FROM events WHERE turn_id=? AND kind='state' AND body='completed')),0)
		FROM events WHERE conversation_id=? AND kind='conversation.title'`, first.TurnID, chat.ID).Scan(&events, &afterReply)
	if err != nil || events != 1 || afterReply != 1 {
		t.Fatalf("title events=%d, after reply=%d, error=%v", events, afterReply, err)
	}
}

func TestConversationTitleRestartsAndRespectsManualTitle(t *testing.T) {
	ctx := t.Context()
	s := testService(t)
	s.Model = conversationTitleTestModel{generate: func(context.Context, model.Call) (*model.Response, error) {
		return nil, errors.New("title worker is not running")
	}}
	chat, err := s.Create(ctx, "one", "", false)
	if err != nil {
		t.Fatal(err)
	}
	fallback := "后台运行之前的消息"
	first, err := s.Submit(ctx, "one", chat.ID, SubmitInput{
		Text: fallback, Mode: "steer", Selection: &ModelSelection{Alias: "first-model", Effort: "high"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.run(ctx, nextJob(t, s, chat.ID)); err != nil {
		t.Fatal(err)
	}
	alias, effort := "later-model", "low"
	if _, err := s.SetPresentation(ctx, "one", chat.ID, Presentation{ModelAlias: &alias, Effort: &effort}); err != nil {
		t.Fatal(err)
	}

	restarted := New(s.DB, s.Blobs, s.Devices, s.Model, 1, s.Log)
	calls := make(chan titleTestCall, 4)
	release := make(chan struct{})
	const generated = "重新启动后生成的标题"
	restarted.ResolveModel = titleTestResolver(calls, release, generated)
	startTitleTestWorker(t, restarted.runConversationTitles)
	got := receiveTitleTestCall(t, calls)
	assertTitleTestPrompt(t, got, "first-model", "high", fallback)
	if _, err := s.SetPresentation(ctx, "one", chat.ID, Presentation{Title: &fallback}); err != nil {
		t.Fatal(err)
	}
	close(release)

	// The single title worker must finish handling the first result before publishing a second one.
	next, err := s.Create(ctx, "one", "", false)
	if err != nil {
		t.Fatal(err)
	}
	submitTest(t, s, next.ID, "另一个聊天的首条消息。", "steer")
	if err := s.run(ctx, nextJob(t, s, next.ID)); err != nil {
		t.Fatal(err)
	}
	titleTestWait(t, func(ctx context.Context) (string, error) {
		value, err := s.Get(ctx, "one", next.ID)
		return value.Title, err
	}, generated)
	if value, err := s.Get(ctx, "one", chat.ID); err != nil || value.Title != fallback {
		t.Fatalf("manual title changed: title=%q error=%v", value.Title, err)
	}
	var events int
	err = s.DB.QueryRowContext(ctx, "SELECT count(*) FROM events WHERE conversation_id=? AND kind='conversation.title'", chat.ID).Scan(&events)
	if err != nil || events != 1 {
		t.Fatalf("manual rename did not invalidate title state once on turn %s: events=%d error=%v", first.TurnID, events, err)
	}
}

func TestConversationTitleFailureKeepsFallbackAndConsumesJob(t *testing.T) {
	ctx := t.Context()
	s := testService(t)
	var calls atomic.Int32
	s.Model = conversationTitleTestModel{generate: func(context.Context, model.Call) (*model.Response, error) {
		calls.Add(1)
		return titleTestResponse(`{"title":""}`), nil
	}}
	chat, err := s.Create(ctx, "one", "", false)
	if err != nil {
		t.Fatal(err)
	}
	const fallback = "首次输入保留为标题"
	submitTest(t, s, chat.ID, fallback, "steer")
	if err := s.run(ctx, nextJob(t, s, chat.ID)); err != nil {
		t.Fatal(err)
	}

	startTitleTestWorker(t, s.runConversationTitles)
	titleTestWait(t, func(ctx context.Context) (string, error) {
		var state string
		err := s.DB.QueryRowContext(ctx, `SELECT CASE WHEN EXISTS(
			SELECT 1 FROM conversation_title_jobs WHERE conversation_id=?
		) THEN 'pending' ELSE 'finished' END`, chat.ID).Scan(&state)
		return state, err
	}, "finished")
	if calls.Load() != 1 {
		t.Fatalf("expected one failed title call, got %d", calls.Load())
	}

	submitTest(t, s, chat.ID, "下一轮不再尝试生成标题。", "steer")
	if err := s.run(ctx, nextJob(t, s, chat.ID)); err != nil {
		t.Fatal(err)
	}
	if value, err := s.Get(ctx, "one", chat.ID); err != nil || value.Title != fallback {
		t.Fatalf("fallback title=%q, error=%v", value.Title, err)
	}
	var pending, events int
	err = s.DB.QueryRowContext(ctx, `SELECT
		(SELECT count(*) FROM conversation_title_jobs WHERE conversation_id=?),
		(SELECT count(*) FROM events WHERE conversation_id=? AND kind='conversation.title')`,
		chat.ID, chat.ID).Scan(&pending, &events)
	if err != nil || pending != 0 || events != 1 || calls.Load() != 1 {
		t.Fatalf("pending jobs=%d title events=%d calls=%d error=%v", pending, events, calls.Load(), err)
	}
}

func TestConversationTitleTimeoutKeepsFallbackAndConsumesJob(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	s := testService(t)
	chat, err := s.Create(ctx, "one", "", false)
	if err != nil {
		t.Fatal(err)
	}
	const fallback = "标题超时后保留首句"
	submitTest(t, s, chat.ID, fallback, "steer")
	if err := s.run(ctx, nextJob(t, s, chat.ID)); err != nil {
		t.Fatal(err)
	}
	item, err := s.DB.Q.AgentConversationTitleJob(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var logs bytes.Buffer
	s.Log = slog.New(slog.NewTextHandler(&logs, nil))
	s.ResolveModel = func(resolve context.Context, _, _, _ string) (model.LanguageModel, error) {
		deadline, ok := resolve.Deadline()
		if !ok {
			t.Fatal("title model resolution has no deadline")
		}
		return conversationTitleTestModel{generate: func(request context.Context, _ model.Call) (*model.Response, error) {
			if got, ok := request.Deadline(); !ok || !got.Equal(deadline) {
				t.Fatalf("title generation deadline=%v, want %v", got, deadline)
			}
			<-request.Done()
			return nil, request.Err()
		}}, nil
	}
	if err := s.processConversationTitle(ctx, item, 20*time.Millisecond); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(logs.String(), "conversation title generation timed out") {
		t.Fatalf("missing title timeout log: %s", logs.String())
	}
	if value, err := s.Get(ctx, "one", chat.ID); err != nil || value.Title != fallback {
		t.Fatalf("fallback title=%q, error=%v", value.Title, err)
	}
	if _, err := s.DB.Q.AgentConversationTitleJob(ctx); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("timed-out title task lookup error=%v", err)
	}
	var events int
	err = s.DB.QueryRowContext(ctx, "SELECT count(*) FROM events WHERE conversation_id=? AND kind=?", chat.ID, conversationTitleEvent).Scan(&events)
	if err != nil || events != 1 {
		t.Fatalf("title events=%d, error=%v", events, err)
	}
}

func TestTemporaryAttachmentTitleStopsWhenDiscarded(t *testing.T) {
	ctx := t.Context()
	s := testService(t)
	calls := make(chan titleTestCall, 1)
	canceled := make(chan error, 1)
	s.ResolveModel = func(_ context.Context, account, alias, effort string) (model.LanguageModel, error) {
		return conversationTitleTestModel{generate: func(ctx context.Context, call model.Call) (*model.Response, error) {
			calls <- titleTestCall{account: account, alias: alias, effort: effort, call: call}
			<-ctx.Done()
			canceled <- ctx.Err()
			return nil, ctx.Err()
		}}, nil
	}
	chat, err := s.CreateTemporaryConversation(ctx, "one", "", "")
	if err != nil {
		t.Fatal(err)
	}
	const name = "会话标题样例.txt"
	if err := s.Blobs.Write(ctx, "one", "/"+name, []byte("仅用文件名生成标题"), 0600, true, false); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Submit(ctx, "one", chat.ID, SubmitInput{
		Paths: []string{"/" + name}, Selection: &ModelSelection{Alias: "fixture", Effort: "low"},
	}); err != nil {
		t.Fatal(err)
	}
	if value, err := s.Get(ctx, "one", chat.ID); err != nil || value.Title != name {
		t.Fatalf("attachment fallback title=%q, error=%v", value.Title, err)
	}
	if err := s.run(ctx, nextJob(t, s, chat.ID)); err != nil {
		t.Fatal(err)
	}
	startTitleTestWorker(t, s.runConversationTitles)
	assertTitleTestPrompt(t, receiveTitleTestCall(t, calls), "fixture", "low", name)
	if err := s.DiscardTemporaryConversation(ctx, "one", chat.ID); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-canceled:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("discarded title context error=%v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("discard did not cancel the title request")
	}
	if _, err := s.DB.Q.AgentConversationTitleJob(ctx); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("discarded title task lookup error=%v", err)
	}
}
