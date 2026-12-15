package server

import (
	"context"
	"log/slog"
	"strconv"
	"testing"
	"time"

	"clara/internal/agent"
	"clara/internal/auth"
	"clara/internal/config"
	"clara/internal/db/entstore"
	v1 "clara/internal/rpc/cloud/v1"
	"clara/internal/testutil"
	"clara/internal/testutil/billingfixture"
	"clara/pkg/model"
	"connectrpc.com/connect"
)

type gatedHeartbeatModel struct {
	agent.Demo
	release <-chan struct{}
}

func (m gatedHeartbeatModel) Stream(ctx context.Context, call model.Call) (model.StreamResponse, error) {
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-m.release:
		return m.Demo.Stream(ctx, call)
	}
}

func TestClaraTimelineHeartbeatActivity(t *testing.T) {
	forEachServerDatabase(t, func(t *testing.T, database *entstore.Store) {
		fixture, client := testConversationStreams(t, database)
		ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
		defer cancel()
		agents := fixture.app.Agents
		release := make(chan struct{})
		agents.Model = gatedHeartbeatModel{release: release}
		owner := fixture.token["one"]
		clara, err := agents.Clara.Ensure(ctx, "one")
		if err != nil {
			t.Fatal(err)
		}
		page := func(before int64) *v1.GetClaraTimelineResponse {
			t.Helper()
			response, err := client.GetClaraTimeline(ctx, preferenceRequest(&v1.GetClaraTimelineRequest{
				Id: clara.ID, Before: before,
			}, owner))
			if err != nil {
				t.Fatal(err)
			}
			if len(response.Msg.Messages) != 0 || len(response.Msg.Turns) != 0 || len(response.Msg.Process) != 0 {
				t.Fatalf("heartbeat visible in chat history: %v", response.Msg)
			}
			return response.Msg
		}
		initial := page(0)
		if initial.HeartbeatRunning {
			t.Fatalf("heartbeat active before claim: %v", initial)
		}
		stream, err := client.WatchConversationWorkspace(ctx, preferenceRequest(&v1.WatchConversationWorkspaceRequest{
			ConversationId: clara.ID, TimelineAfter: initial.Cursor,
		}, owner))
		if err != nil {
			t.Fatal(err)
		}
		defer stream.Close()
		if snapshot := receiveStream(t, stream).GetSnapshot(); snapshot == nil {
			t.Fatal("workspace sent no initial snapshot")
		}
		if _, err := agents.PutTickSubscription(ctx, "one", agent.TickSubscription{Target: "go releases"}); err != nil {
			t.Fatal(err)
		}
		stopped := make(chan struct{})
		go func() {
			defer close(stopped)
			agents.RunAgentTicks(ctx)
		}()
		defer func() {
			cancel()
			<-stopped
		}()
		checkActivity := func(after int64, running bool) int64 {
			t.Helper()
			change := receiveStream(t, stream).GetTimelineEvent()
			if change.GetKind() != "state" || change.GetTurnId() != "" || change.GetSequence() <= after {
				t.Fatalf("unexpected heartbeat event: %v", change)
			}
			current := page(0)
			if current.HeartbeatRunning != running || current.Cursor != change.Sequence {
				t.Fatalf("unexpected heartbeat snapshot: %v, want running=%v at cursor %d", current, running, change.Sequence)
			}
			return change.Sequence
		}
		started := checkActivity(initial.Cursor, true)
		if old := page(1); old.HeartbeatRunning {
			t.Fatalf("heartbeat visible on a historical page: %v", old)
		}
		close(release)
		checkActivity(started, false)
	})
}

func TestClaraTimelinePaginatesMessages(t *testing.T) {
	forEachServerDatabase(t, func(t *testing.T, database *entstore.Store) {
		ctx := t.Context()
		billingfixture.Enable(t, database, 0)
		accounts := auth.Service{DB: database, Config: config.Env{SessionTTL: time.Hour}}
		owner := seedServerAccount(t, ctx, database, "pagination@resident.test", false)
		token, err := accounts.Issue(ctx, owner.ID)
		if err != nil {
			t.Fatal(err)
		}
		agents := agent.New(database, nil, nil, nil, 1, slog.Default())
		app := Server{Auth: accounts, Agents: agents, Log: slog.Default()}
		clara, err := agents.Clara.Ensure(ctx, owner.ID)
		if err != nil {
			t.Fatal(err)
		}
		const pageSize, remainder = 50, 3
		seedUserMessages(t, ctx, database.Message, clara.ID, "history-", "\u5386\u53f2\u6d88\u606f", 2*pageSize+remainder, 0)

		var before int64
		for _, want := range []struct {
			first, count int
			hasOlder     bool
		}{
			{pageSize + remainder + 1, pageSize, true},
			{remainder + 1, pageSize, true},
			{1, remainder, false},
		} {
			page, err := app.GetClaraTimeline(ctx, preferenceRequest(&v1.GetClaraTimelineRequest{Id: clara.ID, Before: before}, token))
			if err != nil {
				t.Fatal(err)
			}
			if len(page.Msg.Messages) != want.count || page.Msg.HasOlder != want.hasOlder {
				t.Fatalf("page before %d: got %d messages with hasOlder=%v", before, len(page.Msg.Messages), page.Msg.HasOlder)
			}
			for i, message := range page.Msg.Messages {
				id := "history-" + strconv.Itoa(want.first+i)
				if message.Id != id {
					t.Fatalf("page before %d: message %d = %q, want %q", before, i, message.Id, id)
				}
			}
			before = page.Msg.Messages[0].Sequence
		}
	})
}

func TestControlClaraClearMessagesRevisesTimeline(t *testing.T) {
	forEachServerDatabase(t, func(t *testing.T, database *entstore.Store) {
		fixture, client := testConversationStreams(t, database)
		ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
		defer cancel()
		owner, other := fixture.token["one"], fixture.token["two"]
		clara, err := fixture.app.Agents.Clara.Ensure(ctx, "one")
		if err != nil {
			t.Fatal(err)
		}
		const oldText = "old clear timeline history"
		seedUserMessages(t, ctx, database.Message, clara.ID, "clear-history-", oldText, 51, 0)
		ordinary, err := fixture.app.Agents.Create(ctx, "one", "Other chat", false)
		if err != nil {
			t.Fatal(err)
		}
		seedUserMessages(t, ctx, database.Message, ordinary.ID, "ordinary-history-", oldText, 1, 0)

		clear := func(id, token string) error {
			t.Helper()
			_, err := client.ControlClara(ctx, preferenceRequest(&v1.ControlClaraRequest{
				Id: id, Action: v1.ClaraAction_CLARA_ACTION_CLEAR_MESSAGES,
			}, token))
			return err
		}
		if err := clear(clara.ID, other); connect.CodeOf(err) != connect.CodeNotFound {
			t.Fatalf("cross-account clear: %v", err)
		}
		if err := clear(ordinary.ID, owner); connect.CodeOf(err) != connect.CodeInvalidArgument {
			t.Fatalf("ordinary conversation clear: %v", err)
		}
		if _, err := client.SetClaraMessageReaction(ctx, preferenceRequest(&v1.SetClaraMessageReactionRequest{
			Id: clara.ID, MessageId: "clear-history-51", Emoji: "👍",
		}, owner)); err != nil {
			t.Fatal(err)
		}
		page := func(before int64) *v1.GetClaraTimelineResponse {
			t.Helper()
			result, err := client.GetClaraTimeline(ctx, preferenceRequest(&v1.GetClaraTimelineRequest{
				Id: clara.ID, Before: before,
			}, owner))
			if err != nil {
				t.Fatal(err)
			}
			return result.Msg
		}
		old := page(0)
		if len(old.Messages) != 50 || !old.HasOlder || len(old.Reactions) != 1 || old.TimelineRevision != 0 {
			t.Fatalf("initial timeline: %d messages, older=%v, %d reactions, revision=%d",
				len(old.Messages), old.HasOlder, len(old.Reactions), old.TimelineRevision)
		}

		stream, err := client.WatchClara(ctx, preferenceRequest(&v1.WatchClaraRequest{
			Id: clara.ID, After: old.Cursor - 1,
		}, owner))
		if err != nil {
			t.Fatal(err)
		}
		defer stream.Close()
		if event := receiveStream(t, stream).GetEvent(); event.GetSequence() != old.Cursor {
			t.Fatalf("initial event: %v", event)
		}
		if err := clear(clara.ID, owner); err != nil {
			t.Fatal(err)
		}
		cleared := receiveStream(t, stream).GetEvent()
		if cleared.GetKind() != agent.TimelineClearedEvent || cleared.GetSequence() <= old.Cursor {
			t.Fatalf("clear event: %v", cleared)
		}
		for _, before := range []int64{0, old.Messages[0].Sequence} {
			snapshot := page(before)
			if len(snapshot.Messages) != 0 || len(snapshot.Turns) != 0 || len(snapshot.Process) != 0 ||
				len(snapshot.Reactions) != 0 || len(snapshot.ContextOperations) != 0 || snapshot.HasOlder ||
				snapshot.TimelineRevision != cleared.Sequence {
				t.Fatalf("cleared timeline before %d: %v", before, snapshot)
			}
		}
		search, err := client.SearchMessages(ctx, preferenceRequest(&v1.SearchMessagesRequest{Term: oldText}, owner))
		if err != nil || len(search.Msg.Hits) != 1 || search.Msg.Hits[0].ConversationId != ordinary.ID {
			t.Fatalf("search after clear: %v, %v", search, err)
		}
		if _, err := client.SendClaraMessage(ctx, preferenceRequest(&v1.SendClaraMessageRequest{
			Id: clara.ID, Text: "first message after clear", RequestId: "after-clear",
		}, owner)); err != nil {
			t.Fatal(err)
		}
		next := page(0)
		if len(next.Messages) != 1 || next.Messages[0].Text != "first message after clear" ||
			next.Messages[0].Sequence <= old.Messages[49].Sequence || next.TimelineRevision != cleared.Sequence || next.Cursor <= cleared.Sequence {
			t.Fatalf("timeline with new message: %v", next)
		}
	})
}

func TestResidentRPCIdentityIsolationAndCompatibility(t *testing.T) {
	ctx := context.Background()
	database, err := testutil.Open(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	billingfixture.Enable(t, database, 0)
	accounts := auth.Service{DB: database, Config: config.Env{Registration: true, SessionTTL: time.Hour}}
	owner := seedServerAccount(t, ctx, database, "owner@resident.test", false)
	other := seedServerAccount(t, ctx, database, "other@resident.test", false)
	token, err := accounts.Issue(ctx, owner.ID)
	if err != nil {
		t.Fatal(err)
	}
	foreign, err := accounts.Issue(ctx, other.ID)
	if err != nil {
		t.Fatal(err)
	}
	agents := agent.New(database, nil, nil, agent.Demo{}, 2, slog.Default())
	app := Server{Auth: accounts, Agents: agents, Log: slog.Default()}
	resident, err := app.GetClara(ctx, preferenceRequest(&v1.GetClaraRequest{}, token))
	if err != nil {
		t.Fatal(err)
	}
	id := resident.Msg.Presentation.Id
	legacy, err := app.CreateConversation(ctx, preferenceRequest(&v1.CreateConversationRequest{Clara: true}, token))
	if err != nil || legacy.Msg.Conversation.Id != id {
		t.Fatalf("legacy identity changed: %v", err)
	}
	if err := database.Conversation.UpdateOneID(id).SetPlanMode(true).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	resident, err = app.GetClara(ctx, preferenceRequest(&v1.GetClaraRequest{}, token))
	if err != nil || resident.Msg.Presentation.PlanMode {
		t.Fatalf("legacy plan flag leaked through resident presentation: %v", err)
	}
	if _, err := app.SetPlanMode(ctx, preferenceRequest(&v1.SetPlanModeRequest{Id: id, Enabled: true}, token)); connect.CodeOf(err) != connect.CodeInvalidArgument {
		t.Fatalf("resident plan mode accepted: %v", err)
	}
	if _, err := app.GetGoal(ctx, preferenceRequest(&v1.GetGoalRequest{Id: id}, token)); connect.CodeOf(err) != connect.CodeInvalidArgument {
		t.Fatalf("resident goal read accepted: %v", err)
	}
	if _, err := app.SetGoal(ctx, preferenceRequest(&v1.SetGoalRequest{Id: id, Action: "start", Objective: "unexpected"}, token)); connect.CodeOf(err) != connect.CodeFailedPrecondition {
		t.Fatalf("resident goal write accepted: %v", err)
	}
	if _, err := app.SendClaraMessage(ctx, preferenceRequest(&v1.SendClaraMessageRequest{Id: id, Text: "wrong account"}, foreign)); connect.CodeOf(err) != connect.CodeNotFound {
		t.Fatalf("cross account send: %v", err)
	}
	if _, err := app.GetClaraTimeline(ctx, preferenceRequest(&v1.GetClaraTimelineRequest{Id: id}, foreign)); connect.CodeOf(err) != connect.CodeNotFound {
		t.Fatalf("cross account read: %v", err)
	}
	ordinary, err := agents.Create(ctx, owner.ID, "ordinary", false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := app.SendClaraMessage(ctx, preferenceRequest(&v1.SendClaraMessageRequest{Id: ordinary.ID, Text: "wrong runtime"}, token)); connect.CodeOf(err) != connect.CodeNotFound {
		t.Fatalf("wrong runtime accepted: %v", err)
	}
	if _, err := app.SetPlanMode(ctx, preferenceRequest(&v1.SetPlanModeRequest{Id: ordinary.ID, Enabled: true}, token)); err != nil {
		t.Fatal(err)
	}
	if err := database.Goal.Create().SetID("legacy-goal").SetConversationID(ordinary.ID).SetObjective("ordinary goal").
		SetState("paused").SetTurnBudget(0).SetTokenBudget(0).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	ordinaryGoal, err := app.GetGoal(ctx, preferenceRequest(&v1.GetGoalRequest{Id: ordinary.ID}, token))
	if err != nil || ordinaryGoal.Msg.GetGoal().GetObjective() != "ordinary goal" {
		t.Fatalf("ordinary goal unavailable: %v", err)
	}
	ordinaryTimeline, err := app.GetTimeline(ctx, preferenceRequest(&v1.GetTimelineRequest{Id: ordinary.ID}, token))
	if err != nil || !ordinaryTimeline.Msg.PlanMode {
		t.Fatalf("ordinary plan mode unavailable: %v", err)
	}
	sent, err := app.SendClaraMessage(ctx, preferenceRequest(&v1.SendClaraMessageRequest{Id: id, Text: "web input", RequestId: "one"}, token))
	if err != nil {
		t.Fatal(err)
	}
	page, err := app.GetClaraTimeline(ctx, preferenceRequest(&v1.GetClaraTimelineRequest{Id: id}, token))
	if err != nil || len(page.Msg.Messages) != 1 || page.Msg.PlanMode {
		t.Fatalf("timeline: %v", err)
	}
	compat, err := app.GetTimeline(ctx, preferenceRequest(&v1.GetTimelineRequest{Id: id}, token))
	if err != nil || compat.Msg.PlanMode {
		t.Fatalf("legacy plan flag leaked through shared timeline: %v", err)
	}
	if page.Msg.Messages[0].ChannelId != "web" || page.Msg.Messages[0].ChannelLabel != "Web" {
		t.Fatal("missing web provenance")
	}
	reactionRequest := &v1.SetClaraMessageReactionRequest{Id: id, MessageId: sent.Msg.MessageId, Emoji: "👍"}
	if _, err := app.SetClaraMessageReaction(ctx, preferenceRequest(reactionRequest, foreign)); connect.CodeOf(err) != connect.CodeNotFound {
		t.Fatalf("foreign reaction accepted: %v", err)
	}
	reaction, err := app.SetClaraMessageReaction(ctx, preferenceRequest(reactionRequest, token))
	if err != nil || reaction.Msg.State.UserEmoji != "👍" || reaction.Msg.State.Version <= page.Msg.Cursor {
		t.Fatalf("user reaction: %+v %v", reaction, err)
	}
	version := reaction.Msg.State.Version
	repeated, err := app.SetClaraMessageReaction(ctx, preferenceRequest(reactionRequest, token))
	if err != nil || repeated.Msg.State.Version != version {
		t.Fatalf("idempotent user reaction: %+v %v", repeated, err)
	}
	snapshot, err := app.GetClaraTimeline(ctx, preferenceRequest(&v1.GetClaraTimelineRequest{Id: id}, token))
	if err != nil || len(snapshot.Msg.Reactions) != 1 || snapshot.Msg.Reactions[0].Version != version {
		t.Fatalf("snapshot reaction: %+v %v", snapshot, err)
	}
	pageEnd := page.Msg.Messages[0].Sequence
	olderQuery := &v1.GetClaraTimelineRequest{Id: id, Before: pageEnd}
	excluded, err := app.GetClaraTimeline(ctx, preferenceRequest(olderQuery, token))
	if err != nil || len(excluded.Msg.Reactions) != 0 {
		t.Fatalf("reaction outside requested page: %+v %v", excluded, err)
	}
	reactionRequest.Emoji = "plain text"
	if _, err := app.SetClaraMessageReaction(ctx, preferenceRequest(reactionRequest, token)); connect.CodeOf(err) != connect.CodeInvalidArgument {
		t.Fatalf("invalid reaction accepted: %v", err)
	}
	reactionRequest.Emoji = ""
	if _, err := app.SetClaraMessageReaction(ctx, preferenceRequest(reactionRequest, token)); err != nil {
		t.Fatal(err)
	}
	olderQuery.ReactionsAfter = &version
	excluded, err = app.GetClaraTimeline(ctx, preferenceRequest(olderQuery, token))
	if err != nil || len(excluded.Msg.Messages) != 0 || len(excluded.Msg.Reactions) != 1 {
		t.Fatalf("missing off-page reaction change: %+v %v", excluded, err)
	}
	if clear := excluded.Msg.Reactions[0]; clear.MessageId != sent.Msg.MessageId || clear.UserEmoji != "" || clear.Version <= version || clear.Version > excluded.Msg.Cursor {
		t.Fatalf("invalid reaction removal: %+v", clear)
	}
	reactionRequest.Id = ordinary.ID
	if _, err := app.SetClaraMessageReaction(ctx, preferenceRequest(reactionRequest, token)); connect.CodeOf(err) != connect.CodeNotFound {
		t.Fatalf("ordinary conversation accepted: %v", err)
	}
	if _, err := app.StopClaraRun(ctx, preferenceRequest(&v1.StopClaraRunRequest{Id: id, TurnId: sent.Msg.TurnId}, token)); err != nil {
		t.Fatal(err)
	}
}
