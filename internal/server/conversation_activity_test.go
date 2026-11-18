package server

import (
	"log/slog"
	"slices"
	"strings"
	"testing"
	"time"

	"clara-cloud/ent"
	"clara-cloud/ent/conversationtitlejob"
	"clara-cloud/ent/event"
	"clara-cloud/ent/run"
	"clara-cloud/internal/agent"
	"clara-cloud/internal/auth"
	"clara-cloud/internal/config"
	"clara-cloud/internal/db/entstore"
	v1 "clara-cloud/internal/rpc/clara/v1"
	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"
)

func TestConversationActivityAndLock(t *testing.T) {
	forEachServerDatabase(t, checkConversationActivityAndLock)
}

func checkConversationActivityAndLock(t *testing.T, database *entstore.Store) {
	ctx := t.Context()
	accounts := auth.Service{DB: database, Config: config.Env{Registration: true, SessionTTL: time.Hour}}
	agents := agent.New(database, nil, nil, nil, 1, slog.Default())
	app := Server{Auth: accounts, Agents: agents, Log: slog.Default()}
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
		value, err := agents.Create(ctx, account, title, clara)
		if err != nil {
			t.Fatal(err)
		}
		return value
	}
	ordinary := chat(owner, "", false)
	resident := chat(owner, "Clara", true)
	foreignChat := chat(other, "其他账号", false)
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
	first := insert("first", id, "ordinary-first", "assistant", strings.Repeat("早", 220), "")
	second := insert("second", id, "ordinary-second", "assistant", "第二次回复", "")
	userInput := insert("user", id, "ordinary-second", "user", "用户消息", "")
	claraWeb := insert("web", clara, "clara-run", "assistant", "Web 回复", "web")
	insert("channel", clara, "clara-run", "assistant", "外部回复", "other")
	foreignSequence := insert("foreign", foreign, "foreign-run", "assistant", "他人回复", "")

	activity := func(token string) map[string]*v1.ConversationActivity {
		t.Helper()
		value, err := app.ListConversationActivity(ctx, preferenceRequest(&v1.ListConversationActivityRequest{}, token))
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
		result, err := app.MarkConversationRead(ctx, preferenceRequest(&v1.MarkConversationReadRequest{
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
		result, err := app.SetConversationLocked(ctx, preferenceRequest(&v1.SetConversationLockedRequest{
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
	if got := activity(token)[id]; !got.TitlePending || got.State != "" || got.LatestReplySequence != second || got.ReadSequence != first || got.Preview != "第二次回复" {
		t.Fatalf("completion was lost or prematurely read: %v", got)
	}
	failed := "ordinary-failed"
	if err := testRun(database.Run, ordinary, failed, run.StateFailed, 3, 3).SetPlanMode(false).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	insert("partial", id, failed, "assistant", "失败的部分输出", "")
	insert("branch-copy", id, "", "assistant", "分支历史", "")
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
	list, err := app.ListConversations(ctx, preferenceRequest(&v1.ListConversationsRequest{}, token))
	if err != nil || !slices.ContainsFunc(list.Msg.Conversations, func(item *v1.Conversation) bool { return item.Id == id && item.Locked }) {
		t.Fatalf("conversation list lost lock: %v %v", list, err)
	}
	if timeline, err := app.GetTimeline(ctx, preferenceRequest(&v1.GetTimelineRequest{Id: id}, token)); err != nil || timeline.Msg.TitlePending {
		t.Fatalf("locked conversation timeline: %v %v", timeline, err)
	}
	if _, err := app.SendMessage(ctx, preferenceRequest(&v1.SendMessageRequest{Id: id, Text: "写入"}, token)); connect.CodeOf(err) != connect.CodeFailedPrecondition {
		t.Fatalf("wrote to locked conversation: %v", err)
	}
	if _, err := app.UpdateConversation(ctx, preferenceRequest(&v1.UpdateConversationRequest{Id: id, Title: proto.String("改名")}, token)); connect.CodeOf(err) != connect.CodeFailedPrecondition {
		t.Fatalf("renamed locked conversation: %v", err)
	}
	if result, err := app.SetConversationPresentation(ctx, preferenceRequest(&v1.SetConversationPresentationRequest{Id: id, Pinned: proto.Bool(true)}, token)); err != nil || !result.Msg.Conversation.Pinned {
		t.Fatalf("could not pin locked conversation: %v %v", result, err)
	}
	if _, err := app.SetMessageFeedback(ctx, preferenceRequest(&v1.SetMessageFeedbackRequest{Id: id, MessageId: "second", Disliked: true}, token)); connect.CodeOf(err) != connect.CodeFailedPrecondition {
		t.Fatalf("modified message feedback in locked conversation: %v", err)
	}
	if _, err := app.DeleteConversation(ctx, preferenceRequest(&v1.DeleteConversationRequest{Id: id}, token)); connect.CodeOf(err) != connect.CodeFailedPrecondition {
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
	if _, err := app.UpdateConversation(ctx, preferenceRequest(&v1.UpdateConversationRequest{Id: id, Archived: proto.Bool(true)}, token)); err != nil {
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
