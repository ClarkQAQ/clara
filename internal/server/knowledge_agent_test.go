package server_test

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"clara/internal/config"
	v1 "clara/internal/rpc/cloud/v1"
	"clara/internal/rpc/cloud/v1/cloudv1connect"
	"clara/internal/selected/account/cloud"
	"clara/internal/selected/agent/cloud"
	"clara/internal/selected/agent/cloud/demo"
	"clara/internal/selected/knowledge/cloud"
	"clara/internal/selected/storage/cloud"
	"clara/internal/server"
	"clara/internal/testutil"
	"clara/internal/testutil/billingfixture"
	"clara/pkg/model"
	"connectrpc.com/connect"
	"google.golang.org/protobuf/types/known/structpb"
)

const wikiRPCEdit = "Agent \u589e\u52a0\u4e86\u53d1\u5e03\u56de\u6eda\u8bf4\u660e\u3002"

type wikiRPCModel struct {
	demo.Fixture
	page string
}

func (m wikiRPCModel) Stream(_ context.Context, call model.Call) (model.StreamResponse, error) {
	const readID = "fixture-page-read"
	const editID = "fixture-page-edit"
	var body string
	var edited, editAllowed, editRequested bool
	for _, tool := range call.Tools {
		editAllowed = editAllowed || tool.GetName() == "edit"
	}
	for _, message := range call.Prompt {
		for _, part := range message.Content {
			if text, ok := model.AsMessagePart[model.TextPart](part); ok && message.Role == model.MessageRoleUser && strings.Contains(text.Text, "\u4e3a\u6b64\u9875\u8865\u4e0a\u56de\u6eda\u8bf4\u660e") {
				editRequested = true
			}
			result, ok := model.AsMessagePart[model.ToolResultPart](part)
			if !ok {
				continue
			}
			text, _ := model.AsToolResultOutputType[model.ToolResultOutputContentText](result.Output)
			if result.ToolCallID == readID && strings.Contains(text.Text, "\u53d1\u5e03") {
				body, _, _ = strings.Cut(text.Text, "\n\nApplicable project instructions:")
			}
			edited = edited || result.ToolCallID == editID && text.Text != ""
		}
	}
	toolStream := func(id, name, input string) model.StreamResponse {
		return func(yield func(model.StreamPart) bool) {
			if yield(model.StreamPart{Type: model.StreamPartTypeToolCall, ID: id, ToolCallName: name, ToolCallInput: input}) {
				yield(model.StreamPart{Type: model.StreamPartTypeFinish, FinishReason: model.FinishReasonToolCalls})
			}
		}
	}
	location := "local:///mnt/发布手册.md"
	if body == "" {
		return toolStream(readID, "read", fmt.Sprintf(`{"path":%q}`, location)), nil
	}
	if editAllowed && editRequested && !edited {
		return toolStream(editID, "edit", fmt.Sprintf(`{"path":%q,"edits":[{"oldText":%q,"newText":%q}]}`, location, body, body+"\n"+wikiRPCEdit+"\n")), nil
	}
	return func(yield func(model.StreamPart) bool) {
		citation := fmt.Sprintf("[\u53d1\u5e03\u624b\u518c](/pages/%s)", m.page)
		for _, part := range []model.StreamPart{
			{Type: model.StreamPartTypeTextStart, ID: "citation"},
			{Type: model.StreamPartTypeTextDelta, ID: "citation", Delta: citation},
			{Type: model.StreamPartTypeTextEnd, ID: "citation"},
			{Type: model.StreamPartTypeFinish, FinishReason: model.FinishReasonStop},
		} {
			if !yield(part) {
				return
			}
		}
	}, nil
}

func TestKnowledgeAgentRPCPageEditAndProjectCitation(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	cfg := config.Env{DataRoot: t.TempDir(), WebRoot: t.TempDir(), BlobBackend: "localfs", MaxFileBytes: 1 << 20}
	if err := os.WriteFile(filepath.Join(cfg.WebRoot, "index.html"), []byte("wiki test shell"), 0600); err != nil {
		t.Fatal(err)
	}
	database, err := testutil.Open(ctx, cfg.DataRoot)
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	billingfixture.Enable(t, database, 0)
	if err := testutil.Account(ctx, database, "one", "one@wiki.test"); err != nil {
		t.Fatal(err)
	}
	objects, err := blob.New(ctx, database, cfg)
	if err != nil {
		t.Fatal(err)
	}
	spaces := knowledge.New(database, objects)
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	agents := agent.New(database, objects, nil, demo.Fixture{}, 2, logger)
	agents.Knowledge = spaces
	app := &server.Server{Context: server.Context{Auth: auth.Service{DB: database, Config: cfg}, Blobs: objects, Agents: agents.Services, Knowledge: spaces, Log: logger}}
	token, err := app.Auth.Issue(ctx, "one")
	if err != nil {
		t.Fatal(err)
	}
	host := httptest.NewServer(app.Handler(cfg))
	defer host.Close()
	pages := cloudv1connect.NewPagesServiceClient(host.Client(), host.URL+"/api/rpc")
	cloud := cloudv1connect.NewCloudServiceClient(host.Client(), host.URL+"/api/rpc")
	page, err := pages.CreatePage(ctx, wikiRPCRequest(token, &v1.CreateKnowledgePageRequest{Title: "\u53d1\u5e03\u624b\u518c", Markdown: "\u539f\u6709\u53d1\u5e03\u8bf4\u660e"}))
	if err != nil {
		t.Fatal(err)
	}
	key := &v1.KnowledgePageKey{PageId: page.Msg.Id}
	agents.Model = wikiRPCModel{page: key.PageId}
	worker, stopWorker := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() { defer close(done); agents.Workers.Run(worker) }()
	defer func() { stopWorker(); <-done }()
	meta, _ := structpb.NewStruct(map[string]any{"context": map[string]any{"kind": "knowledge", "pageId": key.PageId}})
	opened, err := cloud.CreateConversation(ctx, wikiRPCRequest(token, &v1.CreateConversationRequest{Meta: meta}))
	if err != nil {
		t.Fatal(err)
	}
	timeline, err := cloud.GetTimeline(ctx, wikiRPCRequest(token, &v1.GetTimelineRequest{Id: opened.Msg.Conversation.Id}))
	if err != nil || !timeline.Msg.GetPlanMode() {
		t.Fatalf("knowledge conversation did not default to plan mode: %v", err)
	}
	if _, err := cloud.SetPlanMode(ctx, wikiRPCRequest(token, &v1.SetPlanModeRequest{Id: opened.Msg.Conversation.Id, Enabled: false})); err != nil {
		t.Fatal(err)
	}
	watch, err := pages.WatchPage(ctx, wikiRPCRequest(token, &v1.WatchKnowledgePageRequest{PageId: key.PageId,
		ClientId: "one:wiki-rpc-test", SessionId: page.Msg.SessionId, AfterRevision: page.Msg.Revision}))
	if err != nil {
		t.Fatal(err)
	}
	defer watch.Close()
	if _, err := cloud.SendMessage(ctx, wikiRPCRequest(token, &v1.SendMessageRequest{Id: opened.Msg.Conversation.Id, Text: "\u4e3a\u6b64\u9875\u8865\u4e0a\u56de\u6eda\u8bf4\u660e"})); err != nil {
		t.Fatal(err)
	}
	var received bool
	for watch.Receive() {
		if batch := watch.Msg().GetBatch(); batch != nil && batch.ToRevision > page.Msg.Revision {
			received = true
			break
		}
		if current := watch.Msg().GetPage(); current != nil && current.SessionId != page.Msg.SessionId && strings.Contains(current.Markdown, wikiRPCEdit) {
			received = true
			break
		}
	}
	if !received {
		t.Fatalf("live watcher did not receive the Agent edit: %v", watch.Err())
	}
	if err := watch.Close(); err != nil {
		t.Fatal(err)
	}
	updated, err := pages.GetPage(ctx, wikiRPCRequest(token, key))
	if err != nil || !strings.Contains(updated.Msg.Markdown, wikiRPCEdit) {
		t.Fatalf("page did not persist Agent edit: %+v, %v", updated, err)
	}
	sidebar, err := cloud.GetSidebar(ctx, wikiRPCRequest(token, &v1.GetSidebarRequest{}))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := cloud.MakeDirectory(ctx, wikiRPCRequest(token, &v1.MakeDirectoryRequest{Path: "/\u53d1\u5e03\u9879\u76ee"})); err != nil {
		t.Fatal(err)
	}
	files, err := cloud.ListFiles(ctx, wikiRPCRequest(token, &v1.ListFilesRequest{Term: "\u53d1\u5e03\u9879\u76ee"}))
	if err != nil || len(files.Msg.Files) != 1 {
		t.Fatalf("project folder lookup: %+v, %v", files, err)
	}
	folder := files.Msg.Files[0].EntryId
	project, err := cloud.PutSidebarGroup(ctx, wikiRPCRequest(token, &v1.PutSidebarGroupRequest{Version: sidebar.Msg.Sidebar.Version,
		Group: &v1.SidebarGroup{Title: "\u53d1\u5e03\u9879\u76ee", FolderEntryId: &folder}}))
	if err != nil {
		t.Fatal(err)
	}
	chat, err := cloud.CreateConversation(ctx, wikiRPCRequest(token, &v1.CreateConversationRequest{Title: "\u67e5\u9879\u76ee\u77e5\u8bc6", ProjectId: project.Msg.Sidebar.Groups[0].Id}))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := cloud.SendMessage(ctx, wikiRPCRequest(token, &v1.SendMessageRequest{Id: chat.Msg.Conversation.Id, Text: "\u5f15\u7528\u9879\u76ee\u53d1\u5e03\u624b\u518c"})); err != nil {
		t.Fatal(err)
	}
	citation := "/pages/" + key.PageId
	awaitKnowledgeCitation(t, ctx, cloud, token, chat.Msg.Conversation.Id, citation)
	activity, err := cloud.ListConversationActivity(ctx, wikiRPCRequest(token, &v1.ListConversationActivityRequest{}))
	if err != nil || len(activity.Msg.Activities) != 2 {
		t.Fatalf("workspace activity must include both ordinary chats: %+v, %v", activity, err)
	}
	ids := map[string]bool{}
	for _, item := range activity.Msg.Activities {
		ids[item.Id] = true
	}
	if !ids[chat.Msg.Conversation.Id] || !ids[opened.Msg.Conversation.Id] {
		t.Fatalf("shortcut and full chat do not share workspace history: %+v", activity.Msg.Activities)
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, host.URL+citation, nil)
	if err != nil {
		t.Fatal(err)
	}
	response, err := host.Client().Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		t.Fatalf("knowledge citation route returned %d", response.StatusCode)
	}
}

func wikiRPCRequest[T any](token string, value *T) *connect.Request[T] {
	request := connect.NewRequest(value)
	request.Header().Set("Authorization", "Bearer "+token)
	return request
}

func awaitKnowledgeCitation(t *testing.T, ctx context.Context, cloud cloudv1connect.CloudServiceClient, token, chat, citation string) {
	t.Helper()
	for {
		timeline, err := cloud.GetTimeline(ctx, wikiRPCRequest(token, &v1.GetTimelineRequest{Id: chat}))
		if err != nil {
			t.Fatalf("read route response: %v", err)
		}
		for _, message := range timeline.Msg.Messages {
			if message.Role == "assistant" {
				if !strings.Contains(message.Text, citation) {
					t.Fatalf("project reply did not cite %s: %q", citation, message.Text)
				}
				return
			}
		}
		for _, turn := range timeline.Msg.Turns {
			if turn.State == "failed" || turn.State == "interrupted" || turn.State == "completed" {
				t.Fatalf("project reply %s: %s (%v)", turn.State, turn.Error, timeline.Msg.Process)
			}
		}
		select {
		case <-ctx.Done():
			t.Fatal("project reply did not finish")
		case <-time.After(25 * time.Millisecond):
		}
	}
}
