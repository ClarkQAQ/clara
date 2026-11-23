package server

import (
	"context"
	"log/slog"
	"strconv"
	"testing"
	"time"

	"clara-cloud/internal/agent"
	"clara-cloud/internal/auth"
	"clara-cloud/internal/config"
	"clara-cloud/internal/db/entstore"
	v1 "clara-cloud/internal/rpc/clara/v1"
	"clara-cloud/internal/testutil"
	"connectrpc.com/connect"
)

func TestClaraTimelinePaginatesMessages(t *testing.T) {
	forEachServerDatabase(t, func(t *testing.T, database *entstore.Store) {
		ctx := t.Context()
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

func TestResidentRPCIdentityIsolationAndCompatibility(t *testing.T) {
	ctx := context.Background()
	database, err := testutil.Open(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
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
	if _, err := app.SetGoal(ctx, preferenceRequest(&v1.SetGoalRequest{Id: id, Action: "start", Objective: "unexpected"}, token)); connect.CodeOf(err) != connect.CodeInvalidArgument {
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
	if _, err := app.SetGoal(ctx, preferenceRequest(&v1.SetGoalRequest{Id: ordinary.ID, Action: "start", Objective: "ordinary goal"}, token)); err != nil {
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
