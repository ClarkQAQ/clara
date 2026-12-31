package server

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"testing"
	"time"

	"clara/ent/cloud/run"
	"clara/internal/config"
	v1 "clara/internal/rpc/cloud/v1"
	auth "clara/internal/selected/account/cloud"
	agent "clara/internal/selected/agent/cloud"
	msgcontract "clara/internal/selected/channels/agent/contract"
	"clara/internal/testutil"
	"clara/internal/testutil/billingfixture"
	"connectrpc.com/connect"
)

func TestFaceEventsAreLiveOnlyAndExpiredBatchesAdvance(t *testing.T) {
	for _, resident := range []bool{false, true} {
		name := "ordinary"
		if resident {
			name = "Clara"
		}
		t.Run(name, func(t *testing.T) {
			ctx := t.Context()
			database, err := testutil.Open(ctx, t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			defer database.Close()
			if resident {
				billingfixture.Enable(t, database, 0)
			}
			accounts := auth.Service{DB: database, Config: config.Env{Registration: true}}
			owner := seedServerAccount(t, ctx, database, "owner@face.test", false)
			token, err := accounts.Issue(ctx, owner.ID)
			if err != nil {
				t.Fatal(err)
			}
			agents := agent.New(database, nil, nil, nil, 1, slog.Default())
			app := Server{Context: Context{Auth: accounts, Agents: agents.Services, Log: slog.Default()}}
			chat, err := agents.Conversations.Create(ctx, owner.ID, name, resident)
			if err != nil {
				t.Fatal(err)
			}
			if err := testRun(database.Run, chat, "face-run", run.StateRunning, time.Now().UnixMilli(), 1).Exec(ctx); err != nil {
				t.Fatal(err)
			}
			if err := database.Message.Create().SetKey("face-input").SetConversationID(chat.ID).SetTurnID("face-run").
				SetRole("user").SetBody("hello").SetCreatedAt(time.Now().UnixMilli()).Exec(ctx); err != nil {
				t.Fatal(err)
			}
			emit := func(body string) {
				t.Helper()
				if err := agents.Events.Emit(ctx, chat.ID, "face-run", msgcontract.FaceExpressionEventKind, body); err != nil {
					t.Fatal(err)
				}
			}
			for range 130 {
				emit(`{"expression":"happy","expires_at":1}`)
			}
			emit(`{broken`)
			emit(`{"expression":"unknown","expires_at":9999999999999}`)
			var fresh []string
			for _, expression := range []string{"wink", "love", "affirm", "curious", "refuse", "laugh", "skeptical", "relieved", "sad"} {
				body, err := json.Marshal(map[string]any{"expression": expression, "expires_at": time.Now().Add(4 * time.Second).UnixMilli()})
				if err != nil {
					t.Fatal(err)
				}
				fresh = append(fresh, string(body))
				emit(string(body))
			}
			if err := agents.Events.Emit(ctx, chat.ID, "face-run", "test.marker", "done"); err != nil {
				t.Fatal(err)
			}
			checkHistory := func(events []*v1.Event) {
				t.Helper()
				for _, event := range events {
					if event.Kind == msgcontract.FaceExpressionEventKind {
						t.Fatal("snapshot replays Face expressions")
					}
				}
			}
			if resident {
				page, err := app.endpoints().GetClaraTimeline(ctx, preferenceRequest(&v1.GetClaraTimelineRequest{Id: chat.ID}, token))
				if err != nil {
					t.Fatal(err)
				}
				checkHistory(page.Msg.Process)
			} else {
				page, err := app.endpoints().GetTimeline(ctx, preferenceRequest(&v1.GetTimelineRequest{Id: chat.ID}, token))
				if err != nil {
					t.Fatal(err)
				}
				checkHistory(page.Msg.Process)
			}
			stop := errors.New("end fixture stream")
			var received []*v1.Event
			headers := make(http.Header)
			headers.Set("Authorization", "Bearer "+token)
			watchCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
			defer cancel()
			err = app.endpoints().WatchTimeline(watchCtx, headers, chat.ID, 0, func(event *v1.Event) error {
				if event == nil {
					return nil
				}
				if event.Kind == "test.marker" {
					return stop
				}
				received = append(received, event)
				return nil
			})
			if !resident {
				fresh = nil
			}
			if !errors.Is(err, stop) || len(received) != len(fresh) {
				t.Fatalf("unexpected streamed events: %+v %v", received, err)
			}
			for i, event := range received {
				if event.Kind != msgcontract.FaceExpressionEventKind || event.Text != fresh[i] {
					t.Fatalf("unexpected Face event: %+v, want %s", event, fresh[i])
				}
			}
			foreign := seedServerAccount(t, ctx, database, "foreign@face.test", false)
			foreignToken, err := accounts.Issue(ctx, foreign.ID)
			if err != nil {
				t.Fatal(err)
			}
			headers.Set("Authorization", "Bearer "+foreignToken)
			if err := app.endpoints().WatchTimeline(ctx, headers, chat.ID, 0, func(*v1.Event) error {
				t.Error("foreign account received a Face event")
				return stop
			}); connect.CodeOf(err) != connect.CodeNotFound {
				t.Fatalf("foreign Face stream: %v", err)
			}
		})
	}
}
