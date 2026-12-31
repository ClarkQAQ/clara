package titles_test

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	ent "clara/ent/cloud"
	"clara/ent/cloud/conversationcreaterequest"
	"clara/ent/cloud/conversationtitlejob"
	"clara/ent/cloud/event"
	"clara/ent/cloud/message"
	"clara/internal/selected/agent/cloud"
	"clara/internal/selected/agent/cloud/agenttest"
	"clara/internal/selected/agent/cloud/demo"
	chats "clara/internal/selected/chat/cloud"
	"clara/internal/selected/chat/cloud/composer"
	"clara/internal/selected/chat/cloud/host"
	"clara/internal/selected/chat/cloud/titles"
	"clara/pkg/core"
	"clara/pkg/model"
)

const (
	titleTestTool  = "set_conversation_title"
	titleTestReply = "\u9996\u8f6e\u56de\u590d\u6b63\u6587\u3002"
)

type conversationTitleTestModel struct {
	demo.Fixture
	generate func(context.Context, model.Call) (*model.Response, error)
}

func (m conversationTitleTestModel) Generate(ctx context.Context, call model.Call) (*model.Response, error) {
	if model.IsSuggestion(ctx) {
		return m.Fixture.Generate(ctx, call)
	}
	return m.generate(ctx, call)
}

func (conversationTitleTestModel) Stream(context.Context, model.Call) (model.StreamResponse, error) {
	return agenttest.ResidentTextStream(titleTestReply), nil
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
	title, _, err := titles.GenerateConversationTitle(t.Context(), demo.Fixture{}, "high", "\u6574\u7406\u4f1a\u8bae\u7eaa\u8981", titleTestReply)
	if err != nil || title != "Demo \u00b7 \u6574\u7406\u4f1a\u8bae\u7eaa\u8981" {
		t.Fatalf("demo title=%q, error=%v", title, err)
	}
}

func TestConversationFallbackTitleKeepsAutomaticNamingAndIdempotency(t *testing.T) {
	ctx := t.Context()
	s := agenttest.New(t)
	const fallback = "\u65b0\u804a\u5929"
	chat, err := s.Conversations.CreateConversationWithFallback(ctx, "one", "", fallback, false, "", "localized", true, nil)
	if err != nil || chat.Title != fallback {
		t.Fatalf("localized temporary chat: %+v, %v", chat, err)
	}
	agenttest.CountTest(t, 1, s.DB.ConversationTitleJob.Query().Where(conversationtitlejob.ConversationIDEQ(chat.ID)))
	if retry, err := s.Conversations.CreateConversationWithFallback(ctx, "one", "", fallback, false, "", "localized", true, nil); err != nil || retry.ID != chat.ID {
		t.Fatalf("localized temporary chat retry: %+v, %v", retry, err)
	}
	chat, err = s.Conversations.CreateConversationWithFallback(ctx, "one", "Explicit", fallback, false, "", "explicit", false, nil)
	if err != nil || chat.Title != "Explicit" {
		t.Fatalf("explicit chat: %+v, %v", chat, err)
	}
	agenttest.CountTest(t, 0, s.DB.ConversationTitleJob.Query().Where(conversationtitlejob.ConversationIDEQ(chat.ID)))
	requests := s.DB.ConversationCreateRequest.Query().Where(conversationcreaterequest.RequestIDEQ("explicit"))
	if _, err := s.Conversations.CreateInProject(ctx, "one", "Changed", false, "", "explicit"); !errors.Is(err, host.ErrInvalid) {
		t.Fatalf("request reused with a different title: %v", err)
	}
	agenttest.CountTest(t, 1, requests)
}

func TestGenerateConversationTitleRequiresValidToolInput(t *testing.T) {
	valid := model.ToolCallContent{ToolCallID: "title", ToolName: titleTestTool, Input: "{\"title\":\"  \u77ed\u6807\u9898  \"}"}
	cases := []struct {
		name    string
		content model.ResponseContent
		err     error
		want    string
	}{
		{name: "valid", content: model.ResponseContent{valid}, want: "\u77ed\u6807\u9898"},
		{name: "Unicode length limit", content: titleTestResponse(`{"title":"` + strings.Repeat("\u9898", 36) + `"}`).Content, want: strings.Repeat("\u9898", 36)},
		{name: "ignore free text", content: model.ResponseContent{model.TextContent{Text: "ignored"}, valid}, want: "\u77ed\u6807\u9898"},
		{name: "free text only", content: model.ResponseContent{model.TextContent{Text: "\u77ed\u6807\u9898"}}},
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
			title, _, err := titles.GenerateConversationTitle(t.Context(), language, "", "\u7528\u6237\u95ee\u9898", titleTestReply)
			if title != tc.want || (err == nil) != (tc.want != "") {
				t.Fatalf("title=%q, error=%v, want %q", title, err, tc.want)
			}
		})
	}

	for _, tc := range []struct{ name, input string }{
		{"malformed", `{"title":`},
		{"trailing value", "{\"title\":\"\u6807\u9898\"}{}"},
		{"missing", `{}`},
		{"non-string", `{"title":5}`},
		{"blank", `{"title":"  "}`},
		{"line break", "{\"title\":\"\u4e00\\n\u4e8c\"}"},
		{"line separator", "{\"title\":\"\u4e00\\u2028\u4e8c\"}"},
		{"control character", "{\"title\":\"\u4e00\\u0000\u4e8c\"}"},
		{"extra field", "{\"title\":\"\u4e00\",\"other\":\"\u4e8c\"}"},
		{"duplicate field", "{\"title\":\"\u4e00\",\"title\":\"\u4e8c\"}"},
		{"too long", `{"title":"` + strings.Repeat("\u957f", 37) + `"}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			language := conversationTitleTestModel{generate: func(context.Context, model.Call) (*model.Response, error) {
				return titleTestResponse(tc.input), nil
			}}
			title, _, err := titles.GenerateConversationTitle(t.Context(), language, "", "\u7528\u6237\u95ee\u9898", titleTestReply)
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
	if len(prompt) != 2 || prompt[0].Role != model.MessageRoleDeveloper || prompt[1].Role != model.MessageRoleUser ||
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
	s := agenttest.New(t)
	calls := make(chan titleTestCall, 4)
	release := make(chan struct{})
	const generated = "\u9996\u8f6e\u5bf9\u8bdd\u6458\u8981"
	s.ResolveModel = titleTestResolver(calls, release, generated)
	chat, err := s.Conversations.Create(ctx, "one", "", false)
	if err != nil {
		t.Fatal(err)
	}
	fallback := strings.Repeat("\u5b57", 36)
	input := fallback + "\u4ee5\u53ca\u5b8c\u6574\u7684\u9996\u53e5\n\u7b2c\u4e8c\u884c\u5305\u542b \"\u5f15\u53f7\"\u3002"
	first, err := s.Conversations.Submit(ctx, "one", chat.ID, chats.SubmitInput{
		Text:  fallback + "\u4ee5\u53ca\u5b8c\u6574\u7684\u9996\u53e5\n\u7f16\u8f91\u5668\u5c55\u5f00\u7684\u6587\u672c\u3002",
		Draft: &input, Mode: "steer", Selection: &composer.ModelSelection{Alias: "selected-model", Effort: "high"},
	})
	if err != nil {
		t.Fatal(err)
	}
	lookupTitle := func(ctx context.Context) (string, error) {
		value, err := s.Conversations.Get(ctx, "one", chat.ID)
		return value.Title, err
	}
	if got, err := lookupTitle(ctx); err != nil || got != fallback {
		t.Fatalf("initial title=%q, error=%v", got, err)
	}

	startTitleTestWorker(t, s.Workers.Run)
	got := receiveTitleTestCall(t, calls)
	assertTitleTestPrompt(t, got, "selected-model", "high", input)
	current, err := s.DB.Run.Get(ctx, first.TurnID)
	if err != nil {
		t.Fatal(err)
	}
	reply, err := s.DB.Message.Query().Where(message.TurnIDEQ(first.TurnID), message.RoleEQ("assistant")).
		Select(message.FieldBody).String(ctx)
	if err != nil || current.State != "completed" || reply != titleTestReply {
		t.Fatalf("title started before the first reply committed: state=%q reply=%q error=%v", current.State, reply, err)
	}
	if got, err := lookupTitle(ctx); err != nil || got != fallback {
		t.Fatalf("title during generation=%q, error=%v", got, err)
	}
	second := agenttest.SubmitTest(t, s, chat.ID, "\u7ee7\u7eed\u804a\u4e0b\u4e00\u8f6e\u3002", "steer")
	titleTestWait(t, func(ctx context.Context) (string, error) {
		current, err := s.DB.Run.Get(ctx, second.TurnID)
		if err != nil {
			return "", err
		}
		return string(current.State), nil
	}, "completed")
	close(release)
	titleTestWait(t, lookupTitle, generated)

	finished, err := s.DB.Event.Query().Where(event.TurnIDEQ(first.TurnID), event.KindEQ("state"), event.BodyEQ("completed")).OnlyID(ctx)
	if err != nil {
		t.Fatal(err)
	}
	events := s.DB.Event.Query().Where(event.ConversationIDEQ(chat.ID), event.KindEQ(titles.ConversationTitleEvent))
	agenttest.CountTest(t, 1, events.Clone())
	agenttest.CountTest(t, 1, events.Where(event.IDGT(finished)))
}

func TestConversationTitleRestartsAndRespectsManualTitle(t *testing.T) {
	ctx := t.Context()
	s := agenttest.New(t)
	s.Model = conversationTitleTestModel{generate: func(context.Context, model.Call) (*model.Response, error) {
		return nil, errors.New("title worker is not running")
	}}
	chat, err := s.Conversations.Create(ctx, "one", "", false)
	if err != nil {
		t.Fatal(err)
	}
	fallback := "\u540e\u53f0\u8fd0\u884c\u4e4b\u524d\u7684\u6d88\u606f"
	_, err = s.Conversations.Submit(ctx, "one", chat.ID, chats.SubmitInput{
		Text: fallback, Mode: "steer", Selection: &composer.ModelSelection{Alias: "first-model", Effort: "medium", RuntimeMode: core.Swarm},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Execution.Run(ctx, agenttest.NextJob(t, s, chat.ID)); err != nil {
		t.Fatal(err)
	}
	alias, effort := "later-model", "low"
	if _, err := s.Conversations.SetPresentation(ctx, "one", chat.ID, chats.Presentation{ModelAlias: &alias, Effort: &effort}); err != nil {
		t.Fatal(err)
	}

	restarted := agent.New(s.DB, s.Blobs, s.Devices, s.Model, 1, s.Log)
	calls := make(chan titleTestCall, 4)
	release := make(chan struct{})
	const generated = "\u91cd\u65b0\u542f\u52a8\u540e\u751f\u6210\u7684\u6807\u9898"
	restarted.ResolveModel = titleTestResolver(calls, release, generated)
	startTitleTestWorker(t, restarted.Titles.Run)
	got := receiveTitleTestCall(t, calls)
	assertTitleTestPrompt(t, got, "first-model", "medium", fallback)
	if _, err := s.Conversations.SetPresentation(ctx, "one", chat.ID, chats.Presentation{Title: &fallback}); err != nil {
		t.Fatal(err)
	}
	close(release)

	// The single title worker must finish handling the first result before publishing a second one.
	next, err := s.Conversations.Create(ctx, "one", "", false)
	if err != nil {
		t.Fatal(err)
	}
	agenttest.SubmitTest(t, s, next.ID, "\u53e6\u4e00\u4e2a\u804a\u5929\u7684\u9996\u6761\u6d88\u606f\u3002", "steer")
	if err := s.Execution.Run(ctx, agenttest.NextJob(t, s, next.ID)); err != nil {
		t.Fatal(err)
	}
	titleTestWait(t, func(ctx context.Context) (string, error) {
		value, err := s.Conversations.Get(ctx, "one", next.ID)
		return value.Title, err
	}, generated)
	if value, err := s.Conversations.Get(ctx, "one", chat.ID); err != nil || value.Title != fallback {
		t.Fatalf("manual title changed: title=%q error=%v", value.Title, err)
	}
	agenttest.CountTest(t, 1, s.DB.Event.Query().Where(event.ConversationIDEQ(chat.ID), event.KindEQ(titles.ConversationTitleEvent)))
}

func TestConversationTitleFailureKeepsFallbackAndConsumesJob(t *testing.T) {
	ctx := t.Context()
	s := agenttest.New(t)
	var calls atomic.Int32
	s.Model = conversationTitleTestModel{generate: func(context.Context, model.Call) (*model.Response, error) {
		calls.Add(1)
		return titleTestResponse(`{"title":""}`), nil
	}}
	chat, err := s.Conversations.Create(ctx, "one", "", false)
	if err != nil {
		t.Fatal(err)
	}
	const fallback = "\u9996\u6b21\u8f93\u5165\u4fdd\u7559\u4e3a\u6807\u9898"
	agenttest.SubmitTest(t, s, chat.ID, fallback, "steer")
	if err := s.Execution.Run(ctx, agenttest.NextJob(t, s, chat.ID)); err != nil {
		t.Fatal(err)
	}

	startTitleTestWorker(t, s.Titles.Run)
	titleTestWait(t, func(ctx context.Context) (string, error) {
		pending, err := s.DB.ConversationTitleJob.Query().Where(conversationtitlejob.ConversationIDEQ(chat.ID)).Exist(ctx)
		if pending {
			return "pending", err
		}
		return "finished", err
	}, "finished")
	if calls.Load() != 1 {
		t.Fatalf("expected one failed title call, got %d", calls.Load())
	}

	agenttest.SubmitTest(t, s, chat.ID, "\u4e0b\u4e00\u8f6e\u4e0d\u518d\u5c1d\u8bd5\u751f\u6210\u6807\u9898\u3002", "steer")
	if err := s.Execution.Run(ctx, agenttest.NextJob(t, s, chat.ID)); err != nil {
		t.Fatal(err)
	}
	if value, err := s.Conversations.Get(ctx, "one", chat.ID); err != nil || value.Title != fallback {
		t.Fatalf("fallback title=%q, error=%v", value.Title, err)
	}
	agenttest.CountTest(t, 0, s.DB.ConversationTitleJob.Query().Where(conversationtitlejob.ConversationIDEQ(chat.ID)))
	agenttest.CountTest(t, 1, s.DB.Event.Query().Where(event.ConversationIDEQ(chat.ID), event.KindEQ(titles.ConversationTitleEvent)))
	if calls.Load() != 1 {
		t.Fatalf("title generation calls=%d", calls.Load())
	}
}

func TestConversationTitleTimeoutKeepsFallbackAndConsumesJob(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	s := agenttest.New(t)
	chat, err := s.Conversations.Create(ctx, "one", "", false)
	if err != nil {
		t.Fatal(err)
	}
	const fallback = "\u6807\u9898\u8d85\u65f6\u540e\u4fdd\u7559\u9996\u53e5"
	agenttest.SubmitTest(t, s, chat.ID, fallback, "steer")
	if err := s.Execution.Run(ctx, agenttest.NextJob(t, s, chat.ID)); err != nil {
		t.Fatal(err)
	}
	item, err := s.Titles.NextConversationTitleJob(ctx)
	if err != nil {
		t.Fatal(err)
	}
	s.ResolveModel = func(resolve context.Context, _, _, _ string) (model.LanguageModel, error) {
		deadline, ok := resolve.Deadline()
		parent, _ := ctx.Deadline()
		if !ok || deadline != parent {
			t.Fatal("title generation added a separate deadline")
		}
		return conversationTitleTestModel{generate: func(request context.Context, _ model.Call) (*model.Response, error) {
			if got, ok := request.Deadline(); !ok || !got.Equal(deadline) {
				t.Fatalf("title generation deadline=%v, want %v", got, deadline)
			}
			return nil, context.DeadlineExceeded
		}}, nil
	}
	if err := s.Titles.ProcessConversationTitle(ctx, item); err != nil {
		t.Fatal(err)
	}
	if value, err := s.Conversations.Get(ctx, "one", chat.ID); err != nil || value.Title != fallback {
		t.Fatalf("fallback title=%q, error=%v", value.Title, err)
	}
	if _, err := s.Titles.NextConversationTitleJob(ctx); !ent.IsNotFound(err) {
		t.Fatalf("timed-out title task lookup error=%v", err)
	}
	agenttest.CountTest(t, 1, s.DB.Event.Query().Where(event.ConversationIDEQ(chat.ID), event.KindEQ(titles.ConversationTitleEvent)))
}

func TestTemporaryAttachmentTitleStopsWhenDiscarded(t *testing.T) {
	ctx := t.Context()
	s := agenttest.New(t)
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
	chat, err := s.Conversations.CreateTemporaryConversation(ctx, "one", "", "")
	if err != nil {
		t.Fatal(err)
	}
	const name = "\u4f1a\u8bdd\u6807\u9898\u6837\u4f8b.txt"
	if err := s.Blobs.Write(ctx, "one", "/"+name, []byte("\u4ec5\u7528\u6587\u4ef6\u540d\u751f\u6210\u6807\u9898"), 0600, true, false); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Conversations.Submit(ctx, "one", chat.ID, chats.SubmitInput{
		Paths: []string{"/" + name}, Selection: &composer.ModelSelection{Alias: "fixture", Effort: "low"},
	}); err != nil {
		t.Fatal(err)
	}
	if value, err := s.Conversations.Get(ctx, "one", chat.ID); err != nil || value.Title != name {
		t.Fatalf("attachment fallback title=%q, error=%v", value.Title, err)
	}
	if err := s.Execution.Run(ctx, agenttest.NextJob(t, s, chat.ID)); err != nil {
		t.Fatal(err)
	}
	startTitleTestWorker(t, s.Titles.Run)
	assertTitleTestPrompt(t, receiveTitleTestCall(t, calls), "fixture", "low", name)
	if err := s.Conversations.DiscardTemporaryConversation(ctx, "one", chat.ID); err != nil {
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
	if _, err := s.Titles.NextConversationTitleJob(ctx); !ent.IsNotFound(err) {
		t.Fatalf("discarded title task lookup error=%v", err)
	}
}
