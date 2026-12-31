package server

import (
	"log/slog"
	"testing"

	"clara/ent/cloud/conversationtitlejob"
	"clara/ent/cloud/message"
	"clara/ent/cloud/run"
	"clara/internal/config"
	v1 "clara/internal/rpc/cloud/v1"
	auth "clara/internal/selected/account/cloud"
	agent "clara/internal/selected/agent/cloud"
	"clara/internal/selected/agent/cloud/demo"
	"clara/internal/testutil"
	"connectrpc.com/connect"
)

func TestTemporaryConversationRPC(t *testing.T) {
	ctx := t.Context()
	database, err := testutil.Open(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	accounts := auth.Service{DB: database, Config: config.Env{Registration: true}}
	app := Server{Context: Context{Auth: accounts, Agents: agent.New(database, nil, nil, demo.Fixture{}, 1, slog.Default()).Services, Log: slog.Default()}}
	issue := func(email string) string {
		t.Helper()
		account := seedServerAccount(t, ctx, database, email, false)
		token, err := accounts.Issue(ctx, account.ID)
		if err != nil {
			t.Fatal(err)
		}
		return token
	}
	token := issue("owner@temporary.test")
	foreign := issue("other@temporary.test")
	for _, invalid := range []*v1.CreateConversationRequest{
		{Temporary: true, Clara: true}, {Temporary: true, ProjectId: "project"},
		{TemporaryPersonalization: new(true)},
	} {
		_, err := app.endpoints().CreateConversation(ctx, preferenceRequest(invalid, token))
		if connect.CodeOf(err) != connect.CodeInvalidArgument {
			t.Fatalf("invalid temporary create: %v", err)
		}
	}
	create := &v1.CreateConversationRequest{Temporary: true, RequestId: "draft", TemporaryPersonalization: new(false)}
	started, err := app.endpoints().CreateConversation(ctx, preferenceRequest(create, token))
	if err != nil || !started.Msg.Conversation.Temporary || started.Msg.Conversation.TemporaryPersonalization == nil || started.Msg.Conversation.GetTemporaryPersonalization() {
		t.Fatalf("create: %v %v", started, err)
	}
	id := started.Msg.Conversation.Id
	retry, err := app.endpoints().CreateConversation(ctx, preferenceRequest(create, token))
	if err != nil || retry.Msg.Conversation.Id != id {
		t.Fatalf("retried create: %v %v", retry, err)
	}
	for _, personalization := range []*bool{nil, new(true)} {
		changed := &v1.CreateConversationRequest{Temporary: true, RequestId: "draft", TemporaryPersonalization: personalization}
		if _, err := app.endpoints().CreateConversation(ctx, preferenceRequest(changed, token)); connect.CodeOf(err) != connect.CodeInvalidArgument {
			t.Fatalf("reuse request ID with different personalization: %v", err)
		}
	}
	_, err = app.endpoints().CreateConversation(ctx, preferenceRequest(&v1.CreateConversationRequest{RequestId: "draft"}, token))
	if connect.CodeOf(err) != connect.CodeInvalidArgument {
		t.Fatalf("reuse request ID across modes: %v", err)
	}
	sent, err := app.endpoints().SendMessage(ctx, preferenceRequest(&v1.SendMessageRequest{Id: id, Text: "temporary transcript", RequestId: "message"}, token))
	if err != nil {
		t.Fatal(err)
	}
	listed, err := app.endpoints().ListConversations(ctx, preferenceRequest(&v1.ListConversationsRequest{}, token))
	if err != nil || len(listed.Msg.Conversations) != 0 {
		t.Fatalf("temporary in history: %v %v", listed, err)
	}
	activity, err := app.endpoints().ListConversationActivity(ctx, preferenceRequest(&v1.ListConversationActivityRequest{}, token))
	if err != nil || len(activity.Msg.Activities) != 0 {
		t.Fatalf("temporary activity: %v %v", activity, err)
	}
	search := &v1.SearchMessagesRequest{Term: "transcript"}
	results, err := app.endpoints().SearchMessages(ctx, preferenceRequest(search, token))
	if err != nil || len(results.Msg.Hits) != 0 {
		t.Fatalf("temporary search: %v %v", results, err)
	}
	read := &v1.GetTimelineRequest{Id: id}
	_, err = app.endpoints().GetTimeline(ctx, preferenceRequest(read, foreign))
	if connect.CodeOf(err) != connect.CodeNotFound {
		t.Fatalf("foreign read: %v", err)
	}
	if timeline, err := app.endpoints().GetTimeline(ctx, preferenceRequest(read, token)); err != nil || timeline.Msg.TitlePending {
		t.Fatalf("temporary title pending before the first reply: %v %v", timeline, err)
	}
	if err := database.Run.UpdateOneID(sent.Msg.TurnId).SetState(run.StateCompleted).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	messageID, err := database.Message.Query().Where(message.KeyEQ(sent.Msg.MessageId)).OnlyID(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := database.ConversationTitleJob.Update().Where(conversationtitlejob.ConversationIDEQ(id)).
		SetTurnID(sent.Msg.TurnId).SetMessageID(messageID).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	if timeline, err := app.endpoints().GetTimeline(ctx, preferenceRequest(read, token)); err != nil || !timeline.Msg.TitlePending {
		t.Fatalf("temporary title state after the first reply: %v %v", timeline, err)
	}
	save := &v1.SaveTemporaryConversationRequest{Id: id}
	_, err = app.endpoints().SaveTemporaryConversation(ctx, preferenceRequest(save, foreign))
	if connect.CodeOf(err) != connect.CodeNotFound {
		t.Fatalf("foreign save: %v", err)
	}
	discard := &v1.DiscardTemporaryConversationRequest{Id: id}
	if _, err := app.endpoints().DiscardTemporaryConversation(ctx, preferenceRequest(discard, foreign)); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		result, err := app.endpoints().SaveTemporaryConversation(ctx, preferenceRequest(save, token))
		if err != nil {
			t.Fatal(err)
		}
		saved := result.Msg.Conversation
		if saved.Temporary || saved.TemporaryPersonalization != nil || saved.Id != id || saved.Title != "temporary transcript" {
			t.Fatalf("unexpected saved conversation: %v", saved)
		}
	}
	if _, err := app.endpoints().DiscardTemporaryConversation(ctx, preferenceRequest(discard, token)); err != nil {
		t.Fatal(err)
	}
	retry, err = app.endpoints().CreateConversation(ctx, preferenceRequest(create, token))
	if err != nil || retry.Msg.Conversation.Id != id || retry.Msg.Conversation.Temporary {
		t.Fatalf("retried create after save: %v %v", retry, err)
	}
	timeline, err := app.endpoints().GetTimeline(ctx, preferenceRequest(read, token))
	if err != nil || !timeline.Msg.TitlePending || len(timeline.Msg.Messages) != 1 || timeline.Msg.Messages[0].Id != sent.Msg.MessageId ||
		len(timeline.Msg.Turns) != 1 || timeline.Msg.Turns[0].Id != sent.Msg.TurnId {
		t.Fatalf("save did not preserve timeline: %v %v", timeline, err)
	}
	listed, err = app.endpoints().ListConversations(ctx, preferenceRequest(&v1.ListConversationsRequest{}, token))
	if err != nil || len(listed.Msg.Conversations) != 1 || listed.Msg.Conversations[0].Id != id {
		t.Fatalf("saved history: %v %v", listed, err)
	}
	activity, err = app.endpoints().ListConversationActivity(ctx, preferenceRequest(&v1.ListConversationActivityRequest{}, token))
	if err != nil || len(activity.Msg.Activities) != 1 || activity.Msg.Activities[0].Id != id || !activity.Msg.Activities[0].TitlePending {
		t.Fatalf("saved title activity: %v %v", activity, err)
	}
	results, err = app.endpoints().SearchMessages(ctx, preferenceRequest(search, token))
	if err != nil || len(results.Msg.Hits) != 1 || results.Msg.Hits[0].ConversationId != id {
		t.Fatalf("saved search: %v %v", results, err)
	}
}
