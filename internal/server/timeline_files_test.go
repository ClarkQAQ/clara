package server

import (
	"log/slog"
	"slices"
	"testing"
	"time"

	"clara-cloud/internal/agent"
	"clara-cloud/internal/auth"
	"clara-cloud/internal/config"
	"clara-cloud/internal/db"
	v1 "clara-cloud/internal/rpc/clara/v1"
)

func TestTimelineFilesIncludeBothSidesOfPageBoundary(t *testing.T) {
	ctx := t.Context()
	database, err := db.Open(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = database.Close() })
	accounts := auth.Service{DB: database, Config: config.Env{Registration: true, SessionTTL: time.Hour}}
	account, err := accounts.Register(ctx, "file-pages@example.test", "file-pages-test-password")
	if err != nil {
		t.Fatal(err)
	}
	token, err := accounts.Issue(ctx, account.ID)
	if err != nil {
		t.Fatal(err)
	}
	agents := agent.New(database, nil, nil, nil, 1, slog.Default())
	app := Server{Auth: accounts, Agents: agents, Log: slog.Default()}

	for _, name := range []string{"linked", "legacy"} {
		t.Run(name, func(t *testing.T) {
			chat, err := agents.Create(ctx, account.ID, name, false)
			if err != nil {
				t.Fatal(err)
			}
			turn := ""
			if name == "linked" {
				turn = chat.ID + ":turn"
				if _, err := agents.DB.ExecContext(ctx, `INSERT INTO turns (id, conversation_id, state, started_at, plan_mode)
					VALUES (?, ?, 'completed', 1, 0)`, turn, chat.ID); err != nil {
					t.Fatal(err)
				}
			}
			var replySequence int64
			for _, message := range []struct{ suffix, role, body string }{
				{"input", "user", "send files"},
				{"early", "attachment", `{"name":"a.txt","path":"/early/a.txt"}`},
				{"reply", "assistant", "here are the files"},
				{"late", "attachment", `{"name":"b.txt","path":"/late/b.txt"}`},
			} {
				var sequence int64
				err := agents.DB.QueryRowContext(ctx, `INSERT INTO messages (id, conversation_id, turn_id, role, body, created_at)
					VALUES (?, ?, ?, ?, ?, 1) RETURNING sequence`, chat.ID+":"+message.suffix, chat.ID, turn, message.role, message.body).Scan(&sequence)
				if err != nil {
					t.Fatal(err)
				}
				if message.role == "assistant" {
					replySequence = sequence
				}
			}
			group := turn
			if group == "" {
				group = "legacy:" + chat.ID + ":reply"
			}
			for _, request := range []*v1.GetTimelineRequest{
				{Id: chat.ID, Before: replySequence},
				{Id: chat.ID, After: replySequence},
			} {
				response, err := app.GetTimeline(ctx, preferenceRequest(request, token))
				if err != nil {
					t.Fatal(err)
				}
				files := response.Msg.TurnFiles
				if len(files) != 1 || files[0].GroupId != group {
					t.Fatalf("page %v returned file groups %v", request, files)
				}
				var ids []string
				for _, file := range files[0].Messages {
					ids = append(ids, file.Id)
				}
				if !slices.Equal(ids, []string{chat.ID + ":early", chat.ID + ":late"}) {
					t.Fatalf("incomplete file group in page %v: %v", request, ids)
				}
			}
		})
	}
}
