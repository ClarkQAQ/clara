package server

import (
	"context"
	"log/slog"
	"net/http/httptest"
	"testing"
	"time"

	"clara-cloud/internal/agent"
	"clara-cloud/internal/auth"
	"clara-cloud/internal/config"
	v1 "clara-cloud/internal/rpc/clara/v1"
	"clara-cloud/internal/rpc/clara/v1/clarav1connect"
	"clara-cloud/internal/testutil"
	"connectrpc.com/connect"
)

func TestMessageFeedbackRPC(t *testing.T) {
	ctx := context.Background()
	database, err := testutil.Open(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	cfg := config.Env{Registration: true, SessionTTL: time.Hour}
	accounts := auth.Service{DB: database, Config: cfg}
	admin := seedServerAccount(t, ctx, database, "admin@example.test", true)
	owner := seedServerAccount(t, ctx, database, "feedback@example.test", false)
	adminToken, err := accounts.Issue(ctx, admin.ID)
	if err != nil {
		t.Fatal(err)
	}
	ownerToken, err := accounts.Issue(ctx, owner.ID)
	if err != nil {
		t.Fatal(err)
	}
	agents := agent.New(database, nil, nil, nil, 1, slog.Default())
	app := &Server{Auth: accounts, Agents: agents, Log: slog.Default()}
	httpServer := httptest.NewServer(app.Handler(cfg))
	defer httpServer.Close()
	client := clarav1connect.NewCloudServiceClient(httpServer.Client(), httpServer.URL+"/api/rpc")
	chat, err := agents.Create(ctx, owner.ID, "\u5feb\u7167\u6807\u9898", false)
	if err != nil {
		t.Fatal(err)
	}
	seedUserMessages(t, ctx, database.Message, chat.ID, "input-", "\u5bf9\u8bdd\u4e0a\u4e0b\u6587", 30, 0)
	if err := database.Message.Create().SetKey("target").SetConversationID(chat.ID).SetTurnID("").
		SetRole("assistant").SetBody("\u88ab\u8bc4\u4ef7\u7684\u56de\u590d").SetAttachments([]byte(`[{"path":"/file.txt","name":"file.txt"}]`)).
		SetCreatedAt(31).Exec(ctx); err != nil {
		t.Fatal(err)
	}

	negative := v1.MessageFeedback_MESSAGE_FEEDBACK_NEGATIVE
	positive := v1.MessageFeedback_MESSAGE_FEEDBACK_POSITIVE
	unset := v1.MessageFeedback_MESSAGE_FEEDBACK_UNSPECIFIED
	executionError := v1.MessageFeedback_MESSAGE_FEEDBACK_EXECUTION_ERROR
	set := func(token string, disliked bool, feedback *v1.MessageFeedback) (*connect.Response[v1.SetMessageFeedbackResponse], error) {
		t.Helper()
		return client.SetMessageFeedback(ctx, preferenceRequest(&v1.SetMessageFeedbackRequest{
			Id: chat.ID, MessageId: "target", Disliked: disliked, Feedback: feedback,
		}, token))
	}
	if _, err := set(adminToken, true, nil); connect.CodeOf(err) != connect.CodeNotFound {
		t.Fatalf("another account rated the reply: %v", err)
	}
	unknown := v1.MessageFeedback(11)
	if _, err := set(ownerToken, false, &unknown); connect.CodeOf(err) != connect.CodeInvalidArgument {
		t.Fatalf("accepted unknown feedback: %v", err)
	}
	if _, err := set(ownerToken, false, &executionError); connect.CodeOf(err) != connect.CodeInvalidArgument {
		t.Fatalf("accepted system-only feedback: %v", err)
	}
	legacy, err := set(ownerToken, true, nil)
	if err != nil || legacy.Msg.Feedback != negative || legacy.Msg.FeedbackRevision == 0 {
		t.Fatalf("legacy feedback: %v %v", legacy, err)
	}
	changed, err := set(ownerToken, true, &positive)
	if err != nil || changed.Msg.Feedback != positive || changed.Msg.FeedbackRevision <= legacy.Msg.FeedbackRevision {
		t.Fatalf("changed feedback: %v %v", changed, err)
	}
	timeline, err := client.GetTimeline(ctx, preferenceRequest(&v1.GetTimelineRequest{Id: chat.ID}, ownerToken))
	if err != nil {
		t.Fatal(err)
	}
	last := timeline.Msg.Messages[len(timeline.Msg.Messages)-1]
	if last.Id != "target" || last.Disliked || last.Feedback != positive || last.FeedbackRevision != changed.Msg.FeedbackRevision {
		t.Fatalf("timeline metadata: %v", last)
	}
	withdrawn, err := set(ownerToken, true, &unset)
	if err != nil || withdrawn.Msg.Feedback != unset || withdrawn.Msg.FeedbackRevision <= changed.Msg.FeedbackRevision {
		t.Fatalf("withdrawal: %v %v", withdrawn, err)
	}

	list := func(token string, status *v1.MessageFeedback) (*connect.Response[v1.ListAdminMessageFeedbackResponse], error) {
		t.Helper()
		return client.ListAdminMessageFeedback(ctx, preferenceRequest(&v1.ListAdminMessageFeedbackRequest{AccountId: owner.ID, Status: status}, token))
	}
	if _, err := list(ownerToken, nil); connect.CodeOf(err) != connect.CodePermissionDenied {
		t.Fatalf("member listed feedback: %v", err)
	}
	if result, err := list(adminToken, &positive); err != nil || len(result.Msg.Entries) != 0 {
		t.Fatalf("positive filter includes withdrawn feedback: %v %v", result, err)
	}
	result, err := list(adminToken, &unset)
	if err != nil || len(result.Msg.Entries) != 1 {
		t.Fatalf("withdrawn filter: %v %v", result, err)
	}
	entry := result.Msg.Entries[0]
	if entry.GetAccount().GetId() != owner.ID || entry.GetAccount().GetLabel() != owner.Email || entry.ConversationTitle != chat.Title || entry.MessageId != "target" {
		t.Fatalf("feedback entry: %v", entry)
	}

	const failureDetail = "\u6a21\u578b\u8bf7\u6c42\u5931\u8d25\n\u4e0a\u6e38\u6682\u4e0d\u53ef\u7528"
	if err := database.MessageFeedback.Create().SetID(entry.Id + 100).SetAccountID(owner.ID).SetConversationID(chat.ID).
		SetConversationTitle("").SetTurnID("failed-turn").SetFeedback(int64(executionError)).SetExecutionError(failureDetail).
		SetCreatedAt(40).SetUpdatedAt(40).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	failures, err := list(adminToken, &executionError)
	if err != nil || len(failures.Msg.Entries) != 1 {
		t.Fatalf("execution error filter: %v %v", failures, err)
	}
	failure := failures.Msg.Entries[0]
	if failure.Feedback != executionError || failure.TurnId != "failed-turn" || failure.MessageId != "" || failure.ConversationTitle != "" {
		t.Fatalf("execution error entry: %v", failure)
	}
	failureRequest := &v1.GetAdminMessageFeedbackRequest{Id: failure.Id}
	if _, err := client.GetAdminMessageFeedback(ctx, preferenceRequest(failureRequest, ownerToken)); connect.CodeOf(err) != connect.CodePermissionDenied {
		t.Fatalf("member read execution error: %v", err)
	}
	failureDetailResponse, err := client.GetAdminMessageFeedback(ctx, preferenceRequest(failureRequest, adminToken))
	if err != nil || failureDetailResponse.Msg.ExecutionError != failureDetail || len(failureDetailResponse.Msg.Items) != 0 ||
		failureDetailResponse.Msg.NextBefore != 0 || failureDetailResponse.Header().Get("Cache-Control") != "private, no-store" {
		t.Fatalf("execution error detail: %v %v", failureDetailResponse, err)
	}

	detail := func(token string, before int64) (*connect.Response[v1.GetAdminMessageFeedbackResponse], error) {
		t.Helper()
		return client.GetAdminMessageFeedback(ctx, preferenceRequest(&v1.GetAdminMessageFeedbackRequest{Id: entry.Id, Before: before}, token))
	}
	if _, err := detail(ownerToken, 0); connect.CodeOf(err) != connect.CodePermissionDenied {
		t.Fatalf("member read feedback snapshot: %v", err)
	}
	if _, err := client.DeleteConversation(ctx, preferenceRequest(&v1.DeleteConversationRequest{Id: chat.ID}, ownerToken)); err != nil {
		t.Fatal(err)
	}
	latest, err := detail(adminToken, 0)
	if err != nil || len(latest.Msg.Items) != 25 || latest.Msg.NextBefore == 0 || latest.Header().Get("Cache-Control") != "private, no-store" {
		t.Fatalf("latest snapshot page: %v %v", latest, err)
	}
	target := latest.Msg.Items[24].GetMessage()
	if target.GetId() != "target" || target.GetText() != "\u88ab\u8bc4\u4ef7\u7684\u56de\u590d" || len(target.GetAttachmentNames()) != 1 || target.GetAttachmentNames()[0] != "file.txt" {
		t.Fatalf("snapshot target: %v", target)
	}
	older, err := detail(adminToken, latest.Msg.NextBefore)
	if err != nil || len(older.Msg.Items) != 6 || older.Msg.NextBefore != 0 || older.Msg.Items[0].GetMessage().GetId() != "input-1" {
		t.Fatalf("older snapshot page: %v %v", older, err)
	}
	if _, err := client.DeleteAccount(ctx, preferenceRequest(&v1.DeleteAccountRequest{Id: owner.ID}, adminToken)); err != nil {
		t.Fatal(err)
	}
	if _, err := detail(adminToken, 0); connect.CodeOf(err) != connect.CodeNotFound {
		t.Fatalf("feedback survived account deletion: %v", err)
	}
}
