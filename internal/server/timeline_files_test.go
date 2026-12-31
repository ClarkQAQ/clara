package server

import (
	"encoding/json"
	"fmt"
	"log/slog"
	"slices"
	"testing"

	ent "clara/ent/cloud"
	"clara/ent/cloud/run"
	"clara/internal/config"
	v1 "clara/internal/rpc/cloud/v1"
	auth "clara/internal/selected/account/cloud"
	agent "clara/internal/selected/agent/cloud"
	store "clara/internal/store/cloud"
)

func TestTimelineFilesIncludeBothSidesOfPageBoundary(t *testing.T) {
	forEachServerDatabase(t, func(t *testing.T, database *store.Store) {
		ctx := t.Context()
		accounts := auth.Service{DB: database, Config: config.Env{Registration: true}}
		account := seedServerAccount(t, ctx, database, "file-pages@example.test", false)
		token, err := accounts.Issue(ctx, account.ID)
		if err != nil {
			t.Fatal(err)
		}
		agents := agent.New(database, nil, nil, nil, 1, slog.Default())
		app := Server{Context: Context{Auth: accounts, Agents: agents.Services, Log: slog.Default()}}

		for _, name := range []string{"linked", "inherited"} {
			t.Run(name, func(t *testing.T) {
				chat, err := agents.Conversations.Create(ctx, account.ID, name, false)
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
					if turn == "" {
						write.SetDisplayGroupID(chat.ID + ":group")
					}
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
					group = chat.ID + ":group"
				}
				for _, request := range []*v1.GetTimelineRequest{
					{Id: chat.ID, Before: replySequence},
					{Id: chat.ID, After: replySequence},
				} {
					response, err := app.endpoints().GetTimeline(ctx, preferenceRequest(request, token))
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
				response, err := app.endpoints().GetTimeline(ctx, preferenceRequest(&v1.GetTimelineRequest{Id: chat.ID}, token))
				if err != nil || len(response.Msg.Messages) != 4 || !response.Msg.Messages[2].SpeechEligible {
					t.Fatalf("expected four independent rows and speech for the reply: %v, %v", response, err)
				}
			})
		}
	})
}

func TestBranchGroupsAcrossTimelineAndCopyPages(t *testing.T) {
	forEachServerDatabase(t, func(t *testing.T, db *store.Store) {
		ctx := t.Context()
		owner := seedServerAccount(t, ctx, db, "branch-pages@example.test", false)
		agents := agent.New(db, nil, nil, nil, 1, slog.Default())
		app := Server{Context: Context{Auth: auth.Service{DB: db}, Agents: agents.Services, Log: slog.Default()}}
		source, err := agents.Conversations.Create(ctx, owner.ID, "Source", false)
		if err != nil {
			t.Fatal(err)
		}
		var writes []*ent.MessageCreate
		add := func(turn, role, text, file string) {
			key := fmt.Sprintf("msg-%d", len(writes))
			create := db.Message.Create().SetConversationID(source.ID).SetTurnID(turn).SetKey(key).
				SetRole(role).SetBody(text).SetCreatedAt(1)
			if file != "" {
				create.SetAttachment(json.RawMessage(fmt.Sprintf(`{"name":%q,"path":"/%s"}`, file, file)))
			}
			writes = append(writes, create)
		}
		plain := func() {
			turn := fmt.Sprintf("turn-%d", len(writes))
			add(turn, "user", "hello", "")
			add(turn, "assistant", "answer", "")
		}
		for range 49 {
			plain()
		}
		add("split", "user", "send files", "")
		add("split", "assistant", "", "a.txt")
		add("split", "assistant", "[first](attachment:msg-99) [last](attachment:msg-101)", "")
		add("split", "assistant", "", "b.txt")
		add("only", "user", "file only", "")
		add("only", "assistant", "", "c.txt")
		for range 23 {
			plain()
		}
		db.Message.CreateBulk(writes...).ExecX(ctx)
		var previousGroup string
		for range 2 {
			branch, err := agents.Conversations.Branch(ctx, owner.ID, source.ID, "", "")
			if err != nil {
				t.Fatal(err)
			}
			var before int64
			var split string
			seen := make(map[string]bool)
			for page := range 3 {
				result, err := app.endpoints().ReadTimeline(ctx, owner.ID, &v1.GetTimelineRequest{Id: branch.ID, Before: before}, nil)
				if err != nil {
					t.Fatal(err)
				}
				if len(result.Messages) != 50 || result.HasOlder != (page < 2) || len(result.Turns) != 0 || len(result.TurnFiles) != 25 {
					t.Fatalf("page %d: got %d messages, %d turns, %d groups, older=%v", page, len(result.Messages), len(result.Turns), len(result.TurnFiles), result.HasOlder)
				}
				before = result.Messages[0].Sequence
				for i, group := range result.TurnFiles {
					first, last := result.Messages[2*i], result.Messages[2*i+1]
					if group.GroupId == "" || first.TurnId != "" || last.TurnId != "" || seen[first.Id] || seen[last.Id] ||
						!slices.Equal(group.MessageIds, []string{first.Id, last.Id}) {
						t.Fatalf("incorrect inherited members: %v", group)
					}
					seen[first.Id], seen[last.Id] = true, true
					switch {
					case page == 0 && i == 0, page == 1 && i == 24:
						if split != "" && group.GroupId != split || group.GroupId == previousGroup || len(group.Messages) != 2 ||
							group.Messages[0].GetAttachment().GetLinkId() != "msg-99" || group.Messages[1].GetAttachment().GetLinkId() != "msg-101" {
							t.Fatalf("split turn on page %d: %v", page, group)
						}
						split = group.GroupId
					case page == 0 && i == 1:
						if len(group.Messages) != 1 || group.Messages[0].Id != last.Id {
							t.Fatalf("file-only turn: %v", group)
						}
					default:
						if len(group.Messages) != 0 {
							t.Fatalf("unexpected file in plain group: %v", group)
						}
					}
				}
			}
			source, previousGroup = branch, split
		}
	})
}
