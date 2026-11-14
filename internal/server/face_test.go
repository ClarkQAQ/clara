package server

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"testing"
	"time"

	"clara-cloud/internal/agent"
	"clara-cloud/internal/auth"
	"clara-cloud/internal/config"
	"clara-cloud/internal/db"
	v1 "clara-cloud/internal/rpc/clara/v1"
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
			database, err := db.Open(ctx, t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			defer database.Close()
			accounts := auth.Service{DB: database, Config: config.Env{Registration: true, SessionTTL: time.Hour}}
			owner, err := accounts.Register(ctx, "owner@face.test", "face-test-password")
			if err != nil {
				t.Fatal(err)
			}
			token, err := accounts.Issue(ctx, owner.ID)
			if err != nil {
				t.Fatal(err)
			}
			agents := agent.New(database, nil, nil, nil, 1, slog.Default())
			app := Server{Auth: accounts, Agents: agents, Log: slog.Default()}
			chat, err := agents.Create(ctx, owner.ID, name, resident)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := agents.DB.ExecContext(ctx, `INSERT INTO runs(id,conversation_id,state,started_at) VALUES('face-run',?,'running',?)`, chat.ID, time.Now().UnixMilli()); err != nil {
				t.Fatal(err)
			}
			if _, err := agents.DB.ExecContext(ctx, `INSERT INTO messages(id,conversation_id,turn_id,role,body,created_at) VALUES('face-input',?,'face-run','user','hello',?)`, chat.ID, time.Now().UnixMilli()); err != nil {
				t.Fatal(err)
			}
			emit := func(body string) {
				t.Helper()
				if err := agents.Emit(ctx, chat.ID, "face-run", agent.FaceExpressionEventKind, body); err != nil {
					t.Fatal(err)
				}
			}
			for range 130 {
				emit(`{"expression":"happy","expires_at":1}`)
			}
			emit(`{broken`)
			emit(`{"expression":"unknown","expires_at":9999999999999}`)
			var fresh []string
			for _, expression := range []string{"wink", "love", "affirm", "curious", "refuse"} {
				body, err := json.Marshal(map[string]any{"expression": expression, "expires_at": time.Now().Add(4 * time.Second).UnixMilli()})
				if err != nil {
					t.Fatal(err)
				}
				fresh = append(fresh, string(body))
				emit(string(body))
			}
			if err := agents.Emit(ctx, chat.ID, "face-run", "test.marker", "done"); err != nil {
				t.Fatal(err)
			}
			checkHistory := func(events []*v1.Event) {
				t.Helper()
				for _, event := range events {
					if event.Kind == agent.FaceExpressionEventKind {
						t.Fatal("snapshot replays Face expressions")
					}
				}
			}
			if resident {
				page, err := app.GetClaraTimeline(ctx, preferenceRequest(&v1.GetClaraTimelineRequest{Id: chat.ID}, token))
				if err != nil {
					t.Fatal(err)
				}
				checkHistory(page.Msg.Process)
			} else {
				page, err := app.GetTimeline(ctx, preferenceRequest(&v1.GetTimelineRequest{Id: chat.ID}, token))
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
			err = app.watchTimeline(watchCtx, headers, chat.ID, 0, func(event *v1.Event) error {
				if event == nil {
					return nil
				}
				if event.Kind == "test.marker" {
					return stop
				}
				received = append(received, event)
				return nil
			})
			if !errors.Is(err, stop) || len(received) != len(fresh) {
				t.Fatalf("unexpected streamed events: %+v %v", received, err)
			}
			for i, event := range received {
				if event.Kind != agent.FaceExpressionEventKind || event.Text != fresh[i] {
					t.Fatalf("unexpected Face event: %+v, want %s", event, fresh[i])
				}
			}
			foreign, err := accounts.Register(ctx, "foreign@face.test", "face-test-password")
			if err != nil {
				t.Fatal(err)
			}
			foreignToken, err := accounts.Issue(ctx, foreign.ID)
			if err != nil {
				t.Fatal(err)
			}
			headers.Set("Authorization", "Bearer "+foreignToken)
			if err := app.watchTimeline(ctx, headers, chat.ID, 0, func(*v1.Event) error {
				t.Error("foreign account received a Face event")
				return stop
			}); connect.CodeOf(err) != connect.CodeNotFound {
				t.Fatalf("foreign Face stream: %v", err)
			}
		})
	}
}
