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
	"clara-cloud/internal/db"
	v1 "clara-cloud/internal/rpc/clara/v1"
	"clara-cloud/internal/rpc/clara/v1/clarav1connect"
	"connectrpc.com/connect"
)

func TestMessageFeedbackRPC(t *testing.T) {
	ctx := context.Background()
	database, err := db.Open(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	cfg := config.Env{Registration: true, SessionTTL: time.Hour}
	accounts := auth.Service{DB: database, Config: cfg}
	admin, err := accounts.Register(ctx, "admin@example.test", "admin-test-password")
	if err != nil {
		t.Fatal(err)
	}
	owner, err := accounts.Register(ctx, "feedback@example.test", "feedback-test-password")
	if err != nil {
		t.Fatal(err)
	}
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
	client := clarav1connect.NewCloudServiceClient(httpServer.Client(), httpServer.URL+"/rpc")
	chat, err := agents.Create(ctx, owner.ID, "快照标题", false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := agents.DB.ExecContext(ctx, `WITH RECURSIVE numbers(n) AS (VALUES(1) UNION ALL SELECT n+1 FROM numbers WHERE n<30)
		INSERT INTO messages(id,conversation_id,turn_id,role,body,created_at)
		SELECT 'input-'||n,?,'','user','对话上下文',n FROM numbers`, chat.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := agents.DB.ExecContext(ctx, `INSERT INTO messages(id,conversation_id,turn_id,role,body,attachments,created_at)
		VALUES('target',?,'','assistant','被评价的回复','[{"path":"/file.txt","name":"file.txt"}]',31)`, chat.ID); err != nil {
		t.Fatal(err)
	}

	negative := v1.MessageFeedback_MESSAGE_FEEDBACK_NEGATIVE
	positive := v1.MessageFeedback_MESSAGE_FEEDBACK_POSITIVE
	unset := v1.MessageFeedback_MESSAGE_FEEDBACK_UNSPECIFIED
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
	if target.GetId() != "target" || target.GetText() != "被评价的回复" || len(target.GetAttachmentNames()) != 1 || target.GetAttachmentNames()[0] != "file.txt" {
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
