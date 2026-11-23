package server

import (
	"encoding/json"
	"log/slog"
	"slices"
	"testing"
	"time"

	"clara-cloud/ent/run"
	"clara-cloud/internal/agent"
	"clara-cloud/internal/auth"
	"clara-cloud/internal/config"
	v1 "clara-cloud/internal/rpc/clara/v1"
	"clara-cloud/internal/testutil"
)

func TestTimelineFilesIncludeBothSidesOfPageBoundary(t *testing.T) {
	ctx := t.Context()
	database, err := testutil.Open(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = database.Close() })
	accounts := auth.Service{DB: database, Config: config.Env{Registration: true, SessionTTL: time.Hour}}
	account := seedServerAccount(t, ctx, database, "file-pages@example.test", false)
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
				if err := testRun(database.Run, chat, turn, run.StateCompleted, 1, 1).SetPlanMode(false).Exec(ctx); err != nil {
					t.Fatal(err)
				}
			}
			var replySequence int64
			for _, message := range []struct{ suffix, role, body, attachment string }{
				{"input", "user", "send files", ""},
				{"early", "assistant", "", `{"name":"a.txt","path":"/early/a.txt"}`},
				{"reply", "assistant", "here are the files", ""},
				{"late", "assistant", "", `{"name":"b.txt","path":"/late/b.txt"}`},
			} {
				write := database.Message.Create().SetKey(chat.ID + ":" + message.suffix).SetConversationID(chat.ID).
					SetTurnID(turn).SetRole(message.role).SetBody(message.body).SetCreatedAt(1)
				if message.attachment != "" {
					write.SetAttachment(json.RawMessage(message.attachment))
				}
				row, err := write.Save(ctx)
				if err != nil {
					t.Fatal(err)
				}
				if message.suffix == "reply" {
					replySequence = row.ID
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
					if file.Attachment == nil || file.SpeechEligible || file.Text != "" || file.SendKey != file.Id {
						t.Fatalf("file is not an independent attachment message: %v", file)
					}
					ids = append(ids, file.Id)
				}
				if !slices.Equal(ids, []string{chat.ID + ":early", chat.ID + ":late"}) {
					t.Fatalf("incomplete file group in page %v: %v", request, ids)
				}
			}
			response, err := app.GetTimeline(ctx, preferenceRequest(&v1.GetTimelineRequest{Id: chat.ID}, token))
			if err != nil || len(response.Msg.Messages) != 4 || !response.Msg.Messages[2].SpeechEligible {
				t.Fatalf("expected four independent rows and speech for the reply: %v, %v", response, err)
			}
		})
	}
}
