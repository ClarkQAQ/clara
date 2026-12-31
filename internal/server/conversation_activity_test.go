package server

import (
	"log/slog"
	"slices"
	"strings"
	"testing"

	ent "clara/ent/cloud"
	"clara/ent/cloud/conversationtitlejob"
	"clara/ent/cloud/event"
	"clara/ent/cloud/run"
	"clara/internal/config"
	v1 "clara/internal/rpc/cloud/v1"
	auth "clara/internal/selected/account/cloud"
	agent "clara/internal/selected/agent/cloud"
	store "clara/internal/store/cloud"
	"clara/internal/testutil/billingfixture"
	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"
)

func TestConversationActivityAndLock(t *testing.T) {
	forEachServerDatabase(t, checkConversationActivityAndLock)
}

func checkConversationActivityAndLock(t *testing.T, database *store.Store) {
	ctx := t.Context()
	billingfixture.Enable(t, database, 0)
	accounts := auth.Service{DB: database, Config: config.Env{Registration: true}}
	agents := agent.New(database, nil, nil, nil, 1, slog.Default())
	app := Server{Context: Context{Auth: accounts, Agents: agents.Services, Log: slog.Default()}}
	account := func(email string) (string, string) {
		t.Helper()
		value := seedServerAccount(t, ctx, database, email, false)
		token, err := accounts.Issue(ctx, value.ID)
		if err != nil {
			t.Fatal(err)
		}
		return value.ID, token
	}
	owner, token := account("owner@conversation-activity.test")
	other, otherToken := account("other@conversation-activity.test")
	chat := func(account, title string, clara bool) *ent.Conversation {
		t.Helper()
		value, err := agents.Conversations.Create(ctx, account, title, clara)
		if err != nil {
			t.Fatal(err)
		}
		return value
	}
	ordinary := chat(owner, "", false)
	resident := chat(owner, "Clara", true)
	foreignChat := chat(other, "\u5176\u4ed6\u8d26\u53f7", false)
	id, clara, foreign := ordinary.ID, resident.ID, foreignChat.ID

	if err := database.Run.CreateBulk(
		testRun(database.Run, ordinary, "ordinary-first", run.StateCompleted, 1, 1).SetPlanMode(false),
		testRun(database.Run, ordinary, "ordinary-second", run.StateRunning, 2, 2).SetPlanMode(false),
		testRun(database.Run, resident, "clara-run", run.StateQueued, 2, 1).SetPlanMode(false),
		testRun(database.Run, foreignChat, "foreign-run", run.StateCompleted, 1, 1).SetPlanMode(false),
	).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	insert := func(id, conversation, turn, role, body, channel string) int64 {
		t.Helper()
		row, err := database.Message.Create().SetKey(id).SetConversationID(conversation).SetTurnID(turn).
			SetRole(role).SetBody(body).SetChannelID(channel).SetCreatedAt(1).Save(ctx)
		if err != nil {
			t.Fatal(err)
		}
		return row.ID
	}
	first := insert("first", id, "ordinary-first", "assistant", strings.Repeat("\u65e9", 220), "")
	second := insert("second", id, "ordinary-second", "assistant", "\u7b2c\u4e8c\u6b21\u56de\u590d", "")
	userInput := insert("user", id, "ordinary-second", "user", "\u7528\u6237\u6d88\u606f", "")
	claraWeb := insert("web", clara, "clara-run", "assistant", "Web \u56de\u590d", "web")
	insert("channel", clara, "clara-run", "assistant", "\u5916\u90e8\u56de\u590d", "other")
	foreignSequence := insert("foreign", foreign, "foreign-run", "assistant", "\u4ed6\u4eba\u56de\u590d", "")

	activity := func(token string) map[string]*v1.ConversationActivity {
		t.Helper()
		value, err := app.endpoints().ListConversationActivity(ctx, preferenceRequest(&v1.ListConversationActivityRequest{}, token))
		if err != nil {
			t.Fatal(err)
		}
		items := make(map[string]*v1.ConversationActivity)
		for _, item := range value.Msg.Activities {
			items[item.Id] = item
		}
		return items
	}
	items := activity(token)
	if len(items) != 2 || items[id].TitlePending || items[id].State != "running" || items[id].LatestReplySequence != first ||
		len([]rune(items[id].Preview)) != 160 || items[clara].State != "queued" || items[clara].LatestReplySequence != claraWeb {
		t.Fatalf("unexpected activity: %v", items)
	}
	if items := activity(otherToken); len(items) != 1 || items[foreign].LatestReplySequence != foreignSequence {
		t.Fatalf("cross-account activity: %v", items)
	}

	read := func(token, conversation string, sequence int64) (int64, error) {
		result, err := app.endpoints().MarkConversationRead(ctx, preferenceRequest(&v1.MarkConversationReadRequest{
			Id: conversation, ThroughMessageSequence: sequence,
		}, token))
		if err != nil {
			return 0, err
		}
		return result.Msg.ReadSequence, nil
	}
	for _, sequence := range []int64{second, userInput, claraWeb, foreignSequence, foreignSequence + 1} {
		if _, err := read(token, id, sequence); connect.CodeOf(err) != connect.CodeNotFound {
			t.Fatalf("accepted invalid read cursor %d: %v", sequence, err)
		}
	}
	if _, err := read(otherToken, id, first); connect.CodeOf(err) != connect.CodeNotFound {
		t.Fatalf("marked another account's reply read: %v", err)
	}
	if readSequence, err := read(token, id, first); err != nil || readSequence != first {
		t.Fatalf("mark first reply: %d %v", readSequence, err)
	}

	lock := func(token, conversation string, value bool) (*v1.Conversation, error) {
		result, err := app.endpoints().SetConversationLocked(ctx, preferenceRequest(&v1.SetConversationLockedRequest{
			Id: conversation, Locked: value,
		}, token))
		if err != nil {
			return nil, err
		}
		return result.Msg.Conversation, nil
	}
	if _, err := lock(token, id, true); connect.CodeOf(err) != connect.CodeFailedPrecondition {
		t.Fatalf("locked active conversation: %v", err)
	}
	if _, err := lock(otherToken, id, true); connect.CodeOf(err) != connect.CodeNotFound {
		t.Fatalf("locked another account's conversation: %v", err)
	}
	if _, err := lock(token, clara, true); connect.CodeOf(err) != connect.CodeInvalidArgument {
		t.Fatalf("locked Clara: %v", err)
	}

	if err := database.Run.UpdateOneID("ordinary-second").SetState(run.StateCompleted).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	if err := database.ConversationTitleJob.Update().Where(conversationtitlejob.ConversationIDEQ(id)).
		SetTurnID("ordinary-second").SetMessageID(userInput).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	if got := activity(token)[id]; !got.TitlePending || got.State != "" || got.LatestReplySequence != second || got.ReadSequence != first || got.Preview != "\u7b2c\u4e8c\u6b21\u56de\u590d" {
		t.Fatalf("completion was lost or prematurely read: %v", got)
	}
	failed := "ordinary-failed"
	if err := testRun(database.Run, ordinary, failed, run.StateFailed, 3, 3).SetPlanMode(false).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	insert("partial", id, failed, "assistant", "\u5931\u8d25\u7684\u90e8\u5206\u8f93\u51fa", "")
	insert("branch-copy", id, "", "assistant", "\u5206\u652f\u5386\u53f2", "")
	if got := activity(token)[id].LatestReplySequence; got != second {
		t.Fatalf("nonfinal output became unread: %d", got)
	}

	if value, err := lock(token, id, true); err != nil || !value.GetLocked() {
		t.Fatalf("lock idle conversation: %v %v", value, err)
	}
	if _, err := lock(token, id, true); err != nil {
		t.Fatalf("lock retry: %v", err)
	}
	if got := activity(token)[id]; !got.Locked || got.TitlePending || got.LatestReplySequence != second || got.Preview != "" {
		t.Fatalf("invalid locked activity: %v", got)
	}
	list, err := app.endpoints().ListConversations(ctx, preferenceRequest(&v1.ListConversationsRequest{}, token))
	if err != nil || !slices.ContainsFunc(list.Msg.Conversations, func(item *v1.Conversation) bool { return item.Id == id && item.Locked }) {
		t.Fatalf("conversation list lost lock: %v %v", list, err)
	}
	if timeline, err := app.endpoints().GetTimeline(ctx, preferenceRequest(&v1.GetTimelineRequest{Id: id}, token)); err != nil || timeline.Msg.TitlePending {
		t.Fatalf("locked conversation timeline: %v %v", timeline, err)
	}
	if _, err := app.endpoints().SendMessage(ctx, preferenceRequest(&v1.SendMessageRequest{Id: id, Text: "\u5199\u5165"}, token)); connect.CodeOf(err) != connect.CodeFailedPrecondition {
		t.Fatalf("wrote to locked conversation: %v", err)
	}
	if _, err := app.endpoints().UpdateConversation(ctx, preferenceRequest(&v1.UpdateConversationRequest{Id: id, Title: proto.String("\u6539\u540d")}, token)); connect.CodeOf(err) != connect.CodeFailedPrecondition {
		t.Fatalf("renamed locked conversation: %v", err)
	}
	if result, err := app.endpoints().SetConversationPresentation(ctx, preferenceRequest(&v1.SetConversationPresentationRequest{Id: id, Pinned: proto.Bool(true)}, token)); err != nil || !result.Msg.Conversation.Pinned {
		t.Fatalf("could not pin locked conversation: %v %v", result, err)
	}
	if _, err := app.endpoints().SetMessageFeedback(ctx, preferenceRequest(&v1.SetMessageFeedbackRequest{Id: id, MessageId: "second", Feedback: v1.MessageFeedback_MESSAGE_FEEDBACK_NEGATIVE.Enum()}, token)); connect.CodeOf(err) != connect.CodeFailedPrecondition {
		t.Fatalf("modified message feedback in locked conversation: %v", err)
	}
	if _, err := app.endpoints().DeleteConversation(ctx, preferenceRequest(&v1.DeleteConversationRequest{Id: id}, token)); connect.CodeOf(err) != connect.CodeFailedPrecondition {
		t.Fatalf("deleted locked conversation: %v", err)
	}
	for _, through := range []int64{second, first} {
		if sequence, err := read(token, id, through); err != nil || sequence != second {
			t.Fatalf("read cursor regressed: %d %v", sequence, err)
		}
	}
	if value, err := lock(token, id, false); err != nil || value.GetLocked() {
		t.Fatalf("unlock: %v %v", value, err)
	}
	if got := activity(token)[id]; !got.TitlePending {
		t.Fatalf("unlock did not resume title state: %v", got)
	}
	if events, err := database.Event.Query().Where(event.ConversationIDEQ(id), event.KindEQ("lock")).Count(ctx); err != nil || events != 2 {
		t.Fatalf("lock should emit once per change: %d %v", events, err)
	}
	if _, err := app.endpoints().UpdateConversation(ctx, preferenceRequest(&v1.UpdateConversationRequest{Id: id, Archived: proto.Bool(true)}, token)); err != nil {
		t.Fatal(err)
	}
	if got := activity(token)[id]; got.LatestReplySequence != 0 || got.Preview != "" {
		t.Fatalf("archived activity included a reply: %v", got)
	}
	if _, err := lock(token, id, true); err != nil {
		t.Fatal(err)
	}
	if _, err := lock(token, id, false); err != nil {
		t.Fatalf("could not unlock archived conversation: %v", err)
	}
}
