package server

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"testing"
	"time"

	ent "clara/ent/cloud"
	"clara/ent/cloud/agentcontext"
	"clara/ent/cloud/contextoperation"
	"clara/ent/cloud/event"
	"clara/ent/cloud/message"
	"clara/ent/cloud/residentagent"
	"clara/ent/cloud/run"
	"clara/internal/config"
	v1 "clara/internal/rpc/cloud/v1"
	auth "clara/internal/selected/account/cloud"
	agent "clara/internal/selected/agent/cloud"
	"clara/internal/selected/agent/cloud/demo"
	chats "clara/internal/selected/chat/cloud"
	"clara/internal/selected/chat/cloud/api"
	"clara/internal/selected/chat/cloud/suggestions"
	store "clara/internal/store/cloud"
	"clara/internal/testutil/billingfixture"
	"clara/pkg/model"
	"connectrpc.com/connect"
)

func TestPromptSuggestionSnapshots(t *testing.T) {
	forEachServerDatabase(t, func(t *testing.T, database *store.Store) {
		ctx := t.Context()
		f := testLibraryWithStore(t, config.Env{DataRoot: t.TempDir(), BlobBackend: "localfs", MaxFileBytes: 1 << 20}, database)
		app := f.app
		app.Agents = agent.New(database, app.Blobs, nil, demo.Fixture{}, 1, slog.Default()).Services
		chat, err := app.Agents.Conversations.Create(ctx, "one", "Chat", false)
		if err != nil {
			t.Fatal(err)
		}
		personal, err := app.Agents.Conversations.Ensure(ctx, "one")
		if err != nil {
			t.Fatal(err)
		}
		other, err := app.Agents.Conversations.Create(ctx, "two", "Other", false)
		if err != nil {
			t.Fatal(err)
		}
		for _, row := range []*ent.Conversation{chat, personal, other} {
			database.Conversation.UpdateOneID(row.ID).SetSuggestionTurnID("source-" + row.ID).SetPromptSuggestion("continue").ExecX(ctx)
		}
		check := func(before int64, visible bool) {
			t.Helper()
			first, err := app.endpoints().GetTimeline(ctx, wikiRequest(f, "one", &v1.GetTimelineRequest{Id: chat.ID, Before: before}))
			if err != nil {
				t.Fatal(err)
			}
			got := first.Msg.PromptSuggestion
			if visible != (got != nil) || visible && (got.TurnId != "source-"+chat.ID || got.Text != "continue" || got.Pending) {
				t.Fatalf("ordinary snapshot before %d: %v", before, got)
			}
			// The generic timeline also accepts a personal chat ID.
			second, err := app.endpoints().GetTimeline(ctx, wikiRequest(f, "one", &v1.GetTimelineRequest{Id: personal.ID, Before: before}))
			if err != nil {
				t.Fatal(err)
			}
			if second.Msg.PromptSuggestion != nil {
				t.Fatal("personal chat exposed a stale suggestion")
			}
		}
		check(0, true)
		check(1, false)
		check(0, true)
		update := func(enabled bool, version int64) error {
			_, err := app.endpoints().UpdateComposerSettings(ctx, wikiRequest(f, "one", &v1.UpdateComposerSettingsRequest{
				Composer: &v1.ComposerSettings{FollowupMode: "steer", PromptSuggestions: &enabled}, Version: version,
			}))
			return err
		}
		if err := update(false, 1); connect.CodeOf(err) != connect.CodeAborted {
			t.Fatalf("stale disable accepted: %v", err)
		}
		check(0, true)
		if err := update(false, 0); err != nil {
			t.Fatal(err)
		}
		check(0, false)
		if err := update(true, 1); err != nil {
			t.Fatal(err)
		}
		check(0, false)
		for _, row := range []*ent.Conversation{chat, personal} {
			changed := database.Conversation.GetX(ctx, row.ID)
			if changed.SuggestionTurnID != "" || changed.UpdatedAt != row.UpdatedAt || changed.ReadSequence != row.ReadSequence {
				t.Fatalf("unexpected conversation state after disabling suggestions: %v", changed)
			}
		}
		notice := database.Event.Query().Where(event.KindEQ(suggestions.PromptSuggestionEvent)).OnlyX(ctx)
		if notice.ConversationID != chat.ID || notice.Body != "" {
			t.Fatal("expected one empty suggestion refresh for the ordinary chat")
		}
		if database.Conversation.GetX(ctx, other.ID).PromptSuggestion != "continue" {
			t.Fatal("cleared a suggestion in another account")
		}
	})
}

type pendingSuggestionDemo struct {
	demo.Fixture
	started, resume chan struct{}
}

func (m pendingSuggestionDemo) Generate(ctx context.Context, call model.Call) (*model.Response, error) {
	if model.IsSuggestion(ctx) {
		select {
		case m.started <- struct{}{}:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
		select {
		case <-m.resume:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	return m.Fixture.Generate(ctx, call)
}

func TestPromptSuggestionPendingSnapshots(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 12*time.Second)
	defer cancel()
	f := testLibrary(t, 0)
	app := f.app
	db := app.Auth.DB
	language := pendingSuggestionDemo{started: make(chan struct{}), resume: make(chan struct{}, 1)}
	app.Agents = agent.New(db, app.Blobs, nil, language, 1, app.Log).Services
	chat, err := app.Agents.Conversations.Create(ctx, "one", "Chat", false)
	if err != nil {
		t.Fatal(err)
	}
	temporary, err := app.Agents.Conversations.CreateTemporaryConversation(ctx, "one", "Temporary", "")
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		app.Agents.Workers.Run(ctx)
	}()
	defer func() { cancel(); <-done }()
	for _, c := range []*ent.Conversation{chat, temporary} {
		text := "hello"
		if c.Temporary {
			text = "NO_SUGGESTION"
		}
		submitted, err := app.Agents.Conversations.Submit(ctx, "one", c.ID, chats.SubmitInput{Text: text})
		if err != nil {
			t.Fatal(err)
		}
		select {
		case <-language.started:
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
		read := func(server *Server, before int64) *v1.PromptSuggestion {
			t.Helper()
			result, err := server.endpoints().ReadTimeline(ctx, "one", &v1.GetTimelineRequest{Id: c.ID, Before: before}, nil)
			if err != nil {
				t.Fatal(err)
			}
			return result.PromptSuggestion
		}
		for range 2 {
			if got := read(app, 0); got == nil || !got.Pending || got.TurnId != submitted.TurnID || got.Text != "" {
				t.Fatalf("pending snapshot: %v", got)
			}
		}
		restarted := &Server{Context: Context{Auth: app.Auth, Agents: agent.New(db, app.Blobs, nil, language, 1, app.Log).Services}}
		if read(app, 1) != nil || read(restarted, 0) != nil {
			t.Fatal("a historical page or inactive service exposed a pending suggestion")
		}
		changes, stop := db.WatchTimeline(c.ID)
		defer stop()
		language.resume <- struct{}{}
		for !db.Event.Query().Where(event.ConversationIDEQ(c.ID), event.KindEQ(suggestions.PromptSuggestionEvent)).ExistX(ctx) {
			select {
			case <-changes:
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			}
		}
		got := read(app, 0)
		if c.Temporary {
			if got != nil {
				t.Fatalf("empty prediction remained visible: %v", got)
			}
		} else if got == nil || got.Pending || got.TurnId != submitted.TurnID || got.Text == "" || read(restarted, 0).GetText() != got.Text {
			t.Fatalf("completed suggestion was not restored: %v", got)
		}
	}
}

func TestTimelineContinuesPersonalTurnWithoutVisibleInput(t *testing.T) {
	forEachServerDatabase(t, func(t *testing.T, database *store.Store) {
		ctx := t.Context()
		billingfixture.Enable(t, database, 0)
		accounts := auth.Service{DB: database, Config: config.Env{Registration: true}}
		owner := seedServerAccount(t, ctx, database, "resume@example.test", false)
		token, err := accounts.Issue(ctx, owner.ID)
		if err != nil {
			t.Fatal(err)
		}
		agents := agent.New(database, nil, nil, nil, 1, slog.Default())
		app := Server{Context: Context{Auth: accounts, Agents: agents.Services, Log: slog.Default()}}
		chat, err := agents.Conversations.Ensure(ctx, owner.ID)
		if err != nil {
			t.Fatal(err)
		}
		personal, err := database.ResidentAgent.Query().Where(residentagent.ConversationIDEQ(chat.ID)).Only(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if err := database.AgentContext.Update().Where(agentcontext.ConversationIDEQ(chat.ID)).SetVersion(7).Exec(ctx); err != nil {
			t.Fatal(err)
		}
		const turn = "continued-personal-turn"
		checkpoint, err := json.Marshal(map[string]any{
			"ContextVersion": 7, "ModelReplayable": true, "History": []model.Message{model.NewUserMessage("automation")},
		})
		if err != nil {
			t.Fatal(err)
		}
		if err := testRun(database.Run, chat, turn, run.StateFailed, 10, 1).SetFinishedAt(20).SetCheckpoint(checkpoint).Exec(ctx); err != nil {
			t.Fatal(err)
		}
		if err := database.ResidentEvent.Create().SetKey("automation").SetAgentID(personal.ID).SetRunID(turn).
			SetKind("automation").SetBody("automation").SetDelivered(true).SetCreatedAt(10).Exec(ctx); err != nil {
			t.Fatal(err)
		}
		failed, err := database.Event.Create().SetConversationID(chat.ID).SetTurnID(turn).
			SetKind("state").SetBody("failed").SetCreatedAt(20).Save(ctx)
		if err != nil {
			t.Fatal(err)
		}
		latest, err := app.endpoints().GetClaraTimeline(ctx, preferenceRequest(&v1.GetClaraTimelineRequest{Id: chat.ID}, token))
		if err != nil {
			t.Fatal(err)
		}
		if len(latest.Msg.Messages) != 0 || len(latest.Msg.Turns) != 1 || latest.Msg.Turns[0].ContinueSequence != failed.ID {
			t.Fatalf("failed without an eligible continuation: %v", latest.Msg)
		}
		resumed, err := app.endpoints().ContinueTurn(ctx, preferenceRequest(&v1.ContinueTurnRequest{Id: chat.ID, TurnId: turn, FailureSequence: failed.ID}, token))
		if err != nil || resumed.Msg.TurnId != turn {
			t.Fatalf("continue = %v, %v", resumed, err)
		}
		current, err := database.Run.Get(ctx, turn)
		if err != nil || current.State != run.StateRunning || current.FinishedAt != 0 {
			t.Fatalf("personal turn was not reopened: %v, %v", current, err)
		}
	})
}

func TestTimelineRestoresActiveContextRetry(t *testing.T) {
	forEachServerDatabase(t, func(t *testing.T, database *store.Store) {
		ctx := t.Context()
		owner := seedServerAccount(t, ctx, database, "context-retry@example.test", false)
		agents := agent.New(database, nil, nil, nil, 1, slog.Default())
		app := Server{Context: Context{Auth: auth.Service{DB: database}, Agents: agents.Services, Log: slog.Default()}}
		chat, err := agents.Conversations.Create(ctx, owner.ID, "Compaction", false)
		if err != nil {
			t.Fatal(err)
		}
		const operation = "context-retry"
		if err := database.ContextOperation.Create().SetKey(operation).SetConversationID(chat.ID).
			SetAction(contextoperation.ActionCompress).SetState(contextoperation.StateRunning).SetStartedAt(10).SetAfterMessageSequence(0).Exec(ctx); err != nil {
			t.Fatal(err)
		}
		retry, err := database.Event.Create().SetConversationID(chat.ID).SetTurnID(operation).
			SetKind("model.retry").SetBody(`{"scope":"compaction","scope_id":"context-retry"}`).SetCreatedAt(20).Save(ctx)
		if err != nil {
			t.Fatal(err)
		}
		latest, err := app.endpoints().ReadTimeline(ctx, owner.ID, &v1.GetTimelineRequest{Id: chat.ID}, nil)
		if err != nil || len(latest.Process) != 1 || latest.Process[0].Sequence != retry.ID {
			t.Fatalf("compaction retry missing after reload: %v, %v", latest, err)
		}
	})
}

func TestBranchCopyUsesSendRootAcrossBatches(t *testing.T) {
	forEachServerDatabase(t, func(t *testing.T, db *store.Store) {
		ctx := t.Context()
		owner := seedServerAccount(t, ctx, db, "branch-send-root@example.test", false)
		agents := agent.New(db, nil, nil, nil, 1, slog.Default())
		source, err := agents.Conversations.Create(ctx, owner.ID, "Source", false)
		if err != nil {
			t.Fatal(err)
		}
		seedUserMessages(t, ctx, db.Message, source.ID, "earlier-", "before retry", 99, 1)
		db.Message.Create().SetKey("root").SetConversationID(source.ID).SetTurnID("retry").
			SetRole("user").SetBody("read").SetCreatedAt(101).ExecX(ctx)
		file := db.Message.Create().SetKey("file").SetSendKey("root").SetConversationID(source.ID).SetTurnID("retired").
			SetRole("user").SetBody("").SetAttachment(json.RawMessage(`{"name":"a.txt","path":"/a.txt"}`)).SetCreatedAt(101).SaveX(ctx)
		db.Message.Create().SetKey("reply").SetConversationID(source.ID).SetTurnID("retry").
			SetRole("assistant").SetBody("done").SetCreatedAt(102).ExecX(ctx)

		branch, err := agents.Conversations.Branch(ctx, owner.ID, source.ID, "", "")
		if err != nil {
			t.Fatal(err)
		}
		rows := db.Message.Query().Where(message.ConversationIDEQ(branch.ID)).Order(ent.Desc(message.FieldID)).Limit(3).AllX(ctx)
		if len(rows) != 3 || rows[1].SendKey != rows[2].Key || rows[0].DisplayGroupID == "" {
			t.Fatalf("incomplete send in branch: %v", rows)
		}
		for _, row := range rows {
			if row.TurnID != "" || row.DisplayGroupID != rows[0].DisplayGroupID {
				t.Fatalf("retry split across copy batches: %v", rows)
			}
		}
		if got := db.Message.GetX(ctx, file.ID).TurnID; got != "retired" {
			t.Fatalf("source attachment turn changed to %q", got)
		}
	})
}

func TestTimelineUsesSendRootTurnAcrossPageBoundary(t *testing.T) {
	forEachServerDatabase(t, func(t *testing.T, database *store.Store) {
		ctx := t.Context()
		accounts := auth.Service{DB: database, Config: config.Env{Registration: true}}
		owner := seedServerAccount(t, ctx, database, "send-root@example.test", false)
		token, err := accounts.Issue(ctx, owner.ID)
		if err != nil {
			t.Fatal(err)
		}
		agents := agent.New(database, nil, nil, nil, 1, slog.Default())
		app := Server{Context: Context{Auth: accounts, Agents: agents.Services, Log: slog.Default()}}
		chat, err := agents.Conversations.Create(ctx, owner.ID, "\u9644\u4ef6\u65f6\u95f4\u7ebf", false)
		if err != nil {
			t.Fatal(err)
		}
		const rootKey, currentTurn, retiredTurn = "send-root", "current-turn", "removed-turn"
		if err := testRun(database.Run, chat, currentTurn, run.StateStopped, 1, 2).SetFinishedAt(2).Exec(ctx); err != nil {
			t.Fatal(err)
		}
		root, err := database.Message.Create().SetKey(rootKey).SetConversationID(chat.ID).SetTurnID(currentTurn).
			SetRole("user").SetBody("\u8bf7\u67e5\u770b\u9644\u4ef6").SetCreatedAt(1).Save(ctx)
		if err != nil {
			t.Fatal(err)
		}
		var attachments []*ent.Message
		for _, name := range []string{"clip.mp4", "notes.txt"} {
			data := json.RawMessage(fmt.Sprintf(`{"name":%q,"path":%q}`, name, "/files/"+name))
			row, err := database.Message.Create().SetKey(name).SetSendKey(root.Key).SetConversationID(chat.ID).
				SetTurnID(retiredTurn).SetRole("user").SetBody("").SetAttachment(data).SetCreatedAt(1).Save(ctx)
			if err != nil {
				t.Fatal(err)
			}
			attachments = append(attachments, row)
		}
		seedUserMessages(t, ctx, database.Message, chat.ID, "later-", "\u540e\u6765\u7684\u6d88\u606f", chatapi.TimelinePageSize-len(attachments), 2)
		page := func(before int64) *v1.GetTimelineResponse {
			t.Helper()
			res, err := app.endpoints().GetTimeline(ctx, preferenceRequest(&v1.GetTimelineRequest{Id: chat.ID, Before: before}, token))
			if err != nil {
				t.Fatal(err)
			}
			return res.Msg
		}
		checkAttachments := func(messages []*v1.ChatMessage) {
			t.Helper()
			for index, row := range attachments {
				file := messages[index]
				if file.Id != row.Key || file.Sequence != row.ID || file.SendKey != root.Key ||
					file.TurnId != currentTurn || file.GetAttachment().GetName() != row.Key {
					t.Fatalf("attachment %d did not retain its place in the send: %v", index, file)
				}
			}
		}
		latest := page(0)
		if !latest.HasOlder || len(latest.Messages) != chatapi.TimelinePageSize {
			t.Fatalf("unexpected recent page: %d messages, has older = %v", len(latest.Messages), latest.HasOlder)
		}
		checkAttachments(latest.Messages)
		if len(latest.Turns) != 1 || latest.Turns[0].Id != currentTurn || latest.Turns[0].State != string(run.StateStopped) {
			t.Fatalf("attachment page did not include the stopped run: %v", latest.Turns)
		}
		previous := page(latest.Messages[0].Sequence)
		if len(previous.Messages) != 1 || previous.Messages[0].Id != root.Key || previous.Messages[0].TurnId != currentTurn {
			t.Fatalf("unexpected root message page: %v", previous.Messages)
		}
		samePage := page(latest.Messages[len(attachments)].Sequence)
		if len(samePage.Messages) != 1+len(attachments) || samePage.Messages[0].Id != root.Key {
			t.Fatalf("unexpected complete send: %v", samePage.Messages)
		}
		checkAttachments(samePage.Messages[1:])
	})
}

func TestPersonalTimelineKeepsDeliveriesInMessageOrder(t *testing.T) {
	forEachServerDatabase(t, func(t *testing.T, database *store.Store) {
		ctx := t.Context()
		billingfixture.Enable(t, database, 0)
		owner := seedServerAccount(t, ctx, database, "delivery@example.test", false)
		agents := agent.New(database, nil, nil, nil, 1, slog.Default())
		app := Server{Context: Context{Auth: auth.Service{DB: database}, Agents: agents.Services, Log: slog.Default()}}
		chat, err := agents.Conversations.Ensure(ctx, owner.ID)
		if err != nil {
			t.Fatal(err)
		}
		const turn = "personal-delivery"
		if err := testRun(database.Run, chat, turn, run.StateCompleted, 10, 1).SetFinishedAt(20).Exec(ctx); err != nil {
			t.Fatal(err)
		}
		for i, role := range []string{"user", "assistant", "user", "assistant"} {
			key := fmt.Sprintf("message-%d", i)
			if err := database.Message.Create().SetConversationID(chat.ID).SetTurnID(turn).SetKey(key).
				SetRole(role).SetBody(key).SetCreatedAt(10 + int64(i)).Exec(ctx); err != nil {
				t.Fatal(err)
			}
			if err := database.Event.Create().SetConversationID(chat.ID).SetTurnID(turn).
				SetKind("message").SetBody(key).SetCreatedAt(10 + int64(i)).Exec(ctx); err != nil {
				t.Fatal(err)
			}
		}
		page, err := app.endpoints().ReadTimeline(ctx, owner.ID, &v1.GetTimelineRequest{Id: chat.ID}, &chatapi.ClaraTimeline{})
		if err != nil {
			t.Fatal(err)
		}
		if len(page.Messages) != 4 || len(page.Turns) != 1 || len(page.Process) != 0 {
			t.Fatalf("personal deliveries should appear only as messages: %v", page)
		}
		for i, msg := range page.Messages {
			if msg.Id != fmt.Sprintf("message-%d", i) {
				t.Fatalf("unexpected delivery order: %v", page.Messages)
			}
		}
	})
}

func TestTimelineSteeringOrderAcrossPages(t *testing.T) {
	forEachServerDatabase(t, func(t *testing.T, database *store.Store) {
		ctx := t.Context()
		owner := seedServerAccount(t, ctx, database, "steering@example.test", false)
		agents := agent.New(database, nil, nil, nil, 1, slog.Default())
		app := Server{Context: Context{Auth: auth.Service{DB: database}, Agents: agents.Services, Log: slog.Default()}}
		chat, err := agents.Conversations.Create(ctx, owner.ID, "Steering", false)
		if err != nil {
			t.Fatal(err)
		}
		const turn = "steered"
		if err := testRun(database.Run, chat, turn, run.StateCompleted, 10, 1).SetFinishedAt(60).Exec(ctx); err != nil {
			t.Fatal(err)
		}
		file := json.RawMessage(`{"name":"notes.txt","path":"/files/notes.txt"}`)
		message := func(key, role string) *ent.MessageCreate {
			return database.Message.Create().SetConversationID(chat.ID).SetTurnID(turn).SetKey(key).
				SetRole(role).SetBody(key).SetCreatedAt(10)
		}
		messages, err := database.Message.CreateBulk(
			message("prompt", "user"), message("input-file", "user").SetSendKey("prompt").SetAttachment(file),
			message("output-file", "assistant").SetAttachment(file),
			message("legacy", "clara"), message("child", "clara").SetSendKey("legacy").SetAttachment(file),
			message("queued", "user").SetCreatedAt(5), message("answer", "assistant"),
		).Save(ctx)
		if err != nil {
			t.Fatal(err)
		}
		event := func(kind, body string) *ent.EventCreate {
			return database.Event.Create().SetConversationID(chat.ID).SetTurnID(turn).SetKind(kind).SetBody(body).SetCreatedAt(20)
		}
		events, err := database.Event.CreateBulk(
			event("message", ""), event("state", "running"), event("tool", "read"), event("message", ""),
			event("message", ""), event("tool", "write"), event("message", "queued"), event("progress", "done"),
		).Save(ctx)
		if err != nil {
			t.Fatal(err)
		}
		read := func(after int64) []*v1.Event {
			t.Helper()
			page, err := app.endpoints().ReadTimeline(ctx, owner.ID, &v1.GetTimelineRequest{Id: chat.ID, After: after}, nil)
			if err != nil {
				t.Fatal(err)
			}
			return page.Process
		}
		for _, after := range []int64{0, messages[3].ID} {
			got := read(after)
			if len(got) != 5 || got[0].Text != "read" || got[2].Text != "write" || got[4].Text != "done" ||
				got[1].Kind != "steer" || got[1].Text != "legacy" || got[1].Sequence != events[4].ID ||
				got[3].Kind != "steer" || got[3].Text != "queued" || got[3].Sequence != events[6].ID {
				t.Fatalf("unexpected process after %d: %v", after, got)
			}
		}
		// An unmatched legacy event must not move the wrong input into the fold.
		if err := event("message", "").Exec(ctx); err != nil {
			t.Fatal(err)
		}
		if got := read(0); len(got) != 4 || got[2].Kind != "steer" || got[2].Text != "queued" {
			t.Fatalf("ambiguous history affected explicit steering: %v", got)
		}
	})
}

func TestTimelineScopesProcessToMessagePage(t *testing.T) {
	forEachServerDatabase(t, checkTimelineScopesProcessToMessagePage)
}

func checkTimelineScopesProcessToMessagePage(t *testing.T, database *store.Store) {
	ctx := t.Context()
	accounts := auth.Service{DB: database, Config: config.Env{Registration: true}}
	owner := seedServerAccount(t, ctx, database, "owner@example.test", false)
	member := seedServerAccount(t, ctx, database, "member@example.test", false)
	ownerToken, err := accounts.Issue(ctx, owner.ID)
	if err != nil {
		t.Fatal(err)
	}
	memberToken, err := accounts.Issue(ctx, member.ID)
	if err != nil {
		t.Fatal(err)
	}
	agents := agent.New(database, nil, nil, nil, 1, slog.Default())
	app := Server{Context: Context{Auth: accounts, Agents: agents.Services, Log: slog.Default()}}
	chat, err := agents.Conversations.Create(ctx, owner.ID, "\u65f6\u95f4\u7ebf", false)
	if err != nil {
		t.Fatal(err)
	}
	if err := database.Run.CreateBulk(
		testRun(database.Run, chat, "legacy", run.StateCompleted, 10, 1).SetFinishedAt(40),
		testRun(database.Run, chat, "current", run.StateRunning, 100, 2).SetPlanMode(true),
	).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	if err := database.Message.Create().SetKey("legacy-answer").SetConversationID(chat.ID).SetTurnID("legacy").
		SetRole("assistant").SetBody("\u65e7\u56de\u590d").SetCreatedAt(40).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	seedUserMessages(t, ctx, database.Message, chat.ID, "copy-", "\u5206\u652f\u5386\u53f2", chatapi.TimelinePageSize, 40)
	if err := database.Message.Create().SetKey("current-input").SetConversationID(chat.ID).SetTurnID("current").
		SetRole("user").SetBody("\u5f53\u524d\u8bf7\u6c42").SetCreatedAt(541).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	event := func(turn, kind, body string, createdAt int64) *ent.EventCreate {
		return database.Event.Create().SetConversationID(chat.ID).SetTurnID(turn).SetKind(kind).SetBody(body).SetCreatedAt(createdAt)
	}
	if err := database.Event.CreateBulk(
		event("legacy", "state", "running", 20),
		event("legacy", "tool", "legacy_tool", 30),
		event("legacy", "reasoning.summary", "\u5386\u53f2\u6458\u8981", 35),
		event("legacy", "reasoning.preview", "\u8fc7\u671f\u9884\u89c8", 36),
		event("current", "state", "running", 110),
	).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	call, err := event("current", "tool.call", "{\"name\":\"read\",\"category\":\"read\",\"detail\":\"\u5b8c\u6574\u5de5\u5177\u53c2\u6570\",\"status\":\"running\"}", 120).Save(ctx)
	if err != nil {
		t.Fatal(err)
	}
	sequence := call.ID
	if err := database.Event.CreateBulk(
		event("current", "tool.result", fmt.Sprintf("{\"call\":%d,\"detail\":\"\u5b8c\u6574\u5de5\u5177\u7ed3\u679c\",\"status\":\"completed\"}", sequence), 130),
		event("current", "reasoning.text", "\u5f53\u524d\u601d\u8003", 140),
		event("current", "text.delta", "\u65e7\u7684\u90e8\u5206\u56de\u590d", 150),
		event("current", "progress", "", 160),
		event("current", "text.delta", "\u5f53\u524d\u90e8\u5206\u56de\u590d", 170),
	).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	getPage := func(before int64) *v1.GetTimelineResponse {
		t.Helper()
		req := connect.NewRequest(&v1.GetTimelineRequest{Id: chat.ID, Before: before})
		req.Header().Set("Authorization", "Bearer "+ownerToken)
		res, err := app.endpoints().GetTimeline(ctx, req)
		if err != nil {
			t.Fatal(err)
		}
		return res.Msg
	}
	latest := getPage(0)
	if !latest.HasOlder || len(latest.Messages) != chatapi.TimelinePageSize || len(latest.Turns) != 1 || len(latest.Process) != 5 {
		t.Fatalf("unexpected recent page: messages=%d turns=%d events=%d", len(latest.Messages), len(latest.Turns), len(latest.Process))
	}
	if latest.Messages[0].Id != "copy-2" || latest.Messages[len(latest.Messages)-1].Id != "current-input" {
		t.Fatal("recent page has unexpected message boundaries")
	}
	if turn := latest.Turns[0]; turn.Mode != v1.TurnMode_TURN_MODE_PLAN || turn.StartedAt != 110 || turn.FinishedAt != 0 {
		t.Fatalf("invalid timing or mode: %v", turn)
	}
	if summary := latest.Process[0]; summary.Text != "" || summary.Tool.GetCallSequence() != sequence {
		t.Fatalf("tool details leaked or summary absent: %v", summary)
	}
	if event := latest.Process[2]; event.Kind != "reasoning.text" || event.Text != "\u5f53\u524d\u601d\u8003" {
		t.Fatalf("missing reasoning: %v", event)
	}
	if event := latest.Process[4]; event.Kind != "text.delta" || event.Text != "\u5f53\u524d\u90e8\u5206\u56de\u590d" {
		t.Fatalf("invalid process delta after progress: %v", event)
	}
	old := getPage(latest.Messages[0].Sequence)
	if len(old.Messages) != 2 || old.Messages[0].Id != "legacy-answer" || old.Messages[1].Id != "copy-1" {
		t.Fatalf("older page has unexpected messages: %v", old.Messages)
	}
	if old.HasOlder || len(old.Turns) != 1 || old.Turns[0].Mode != v1.TurnMode_TURN_MODE_UNSPECIFIED ||
		old.Turns[0].StartedAt != 20 || old.Turns[0].FinishedAt != 40 || len(old.Process) != 2 ||
		old.Process[0].Text != "legacy_tool" || old.Process[1].Kind != "reasoning.summary" || old.Process[1].Text != "\u5386\u53f2\u6458\u8981" {
		t.Fatalf("legacy page lost process data: %v", old)
	}
	details := func(token string) (*connect.Response[v1.GetToolCallDetailsResponse], error) {
		req := connect.NewRequest(&v1.GetToolCallDetailsRequest{Id: chat.ID, CallSequence: sequence})
		req.Header().Set("Authorization", "Bearer "+token)
		return app.endpoints().GetToolCallDetails(ctx, req)
	}
	detail, err := details(ownerToken)
	if err != nil || detail.Msg.Output != "\u5b8c\u6574\u5de5\u5177\u7ed3\u679c" || detail.Msg.Input != "\u5b8c\u6574\u5de5\u5177\u53c2\u6570" || detail.Msg.Status != "completed" {
		t.Fatalf("tool details: %v %v", detail, err)
	}
	if _, err := details(memberToken); connect.CodeOf(err) != connect.CodeNotFound {
		t.Fatalf("cross-account tool lookup returned %v", err)
	}
}

func TestTimelineQuestionMessage(t *testing.T) {
	const body = `[{"id":"x","text":"Which?","options":["A","B"]},{"id":"y","text":"Why?"}]`
	row := &ent.Event{ID: 42, TurnID: "ask", Kind: "question", Body: body, CreatedAt: 1234}
	event := chatapi.AsEvent(row)
	prompt := event.QuestionMessage
	if event.Text != body || prompt == nil || prompt.Id != "question:42" || prompt.Role != "assistant" ||
		prompt.TurnId != row.TurnID || prompt.CreatedAt != row.CreatedAt || prompt.Sequence != 0 ||
		prompt.Text != "Which?\n1. A\n2. B\n\nWhy?" || !prompt.SpeechEligible {
		t.Fatalf("unexpected question event: %v", event)
	}
	for _, kind := range []string{"question.async", "question.answered", "question.canceled"} {
		row.Kind = kind
		if chatapi.AsEvent(row).QuestionMessage != nil {
			t.Fatalf("unexpected message for %s", kind)
		}
	}
}

func TestPendingQuestionSurvivesTimelinePagination(t *testing.T) {
	forEachServerDatabase(t, checkPendingQuestionSurvivesTimelinePagination)
}

func checkPendingQuestionSurvivesTimelinePagination(t *testing.T, database *store.Store) {
	ctx := t.Context()
	accounts := auth.Service{DB: database, Config: config.Env{Registration: true}}
	register := func(email string) (string, string) {
		t.Helper()
		account := seedServerAccount(t, ctx, database, email, false)
		token, err := accounts.Issue(ctx, account.ID)
		if err != nil {
			t.Fatal(err)
		}
		return account.ID, token
	}
	owner, token := register("owner@question.test")
	_, foreign := register("foreign@question.test")
	agents := agent.New(database, nil, nil, nil, 1, slog.Default())
	app := Server{Context: Context{Auth: accounts, Agents: agents.Services, Log: slog.Default()}}
	chat, err := agents.Conversations.Create(ctx, owner, "\u65e7\u95ee\u9898", false)
	if err != nil {
		t.Fatal(err)
	}
	if err := testRun(database.Run, chat, "ask", run.StateCompleted, 1, 1).SetFinishedAt(2).SetPlanMode(false).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	if err := database.Message.Create().SetKey("ask-input").SetConversationID(chat.ID).SetTurnID("ask").
		SetRole("user").SetBody("\u8bf7\u63d0\u95ee").SetCreatedAt(1).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	waitEvent, err := database.Event.Create().SetConversationID(chat.ID).SetTurnID("ask").SetKind("question.async").
		SetBody("[{\"id\":\"color\",\"text\":\"\u9009\u4ec0\u4e48\u989c\u8272\uff1f\"}]").SetCreatedAt(1).Save(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := database.QuestionWait.Create().SetEventSequence(waitEvent.ID).SetConversationID(chat.ID).SetTurnID("ask").
		SetCallID("tool-call").SetDeadlineMs(2).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	seedUserMessages(t, ctx, database.Message, chat.ID, "later-", "\u540e\u6765\u7684\u6d88\u606f", chatapi.TimelinePageSize, 2)
	page := func(before int64) *v1.GetTimelineResponse {
		t.Helper()
		value, err := app.endpoints().GetTimeline(ctx, preferenceRequest(&v1.GetTimelineRequest{Id: chat.ID, Before: before}, token))
		if err != nil {
			t.Fatal(err)
		}
		return value.Msg
	}
	latest := page(0)
	if len(latest.Messages) != chatapi.TimelinePageSize || len(latest.Process) != 0 || len(latest.PendingQuestions) != 1 {
		t.Fatalf("latest page did not include the pending question independently: %v", latest.PendingQuestions)
	}
	question := latest.PendingQuestions[0]
	if question.Kind != "question.async" || question.TurnId != "ask" || question.Sequence > latest.Cursor {
		t.Fatalf("unexpected pending question: %v", question)
	}
	older := page(latest.Messages[0].Sequence)
	if len(older.PendingQuestions) != 0 || len(older.Process) != 1 || older.Process[0].Sequence != question.Sequence {
		t.Fatalf("older page scoped the question incorrectly: process=%v pending=%v", older.Process, older.PendingQuestions)
	}
	answer := &v1.AnswerQuestionRequest{Id: chat.ID, TurnId: question.TurnId, QuestionSequence: question.Sequence, Answers: map[string]string{"color": "  \u84dd\u8272\n\u548c\u7eff\u8272  "}}
	if _, err := app.endpoints().AnswerQuestion(ctx, preferenceRequest(answer, foreign)); connect.CodeOf(err) != connect.CodeNotFound {
		t.Fatalf("foreign answer returned %v", err)
	}
	for range 2 {
		if _, err := app.endpoints().AnswerQuestion(ctx, preferenceRequest(answer, token)); err != nil {
			t.Fatal(err)
		}
	}
	latest = page(0)
	if len(latest.PendingQuestions) != 0 {
		t.Fatalf("answered question is still pending: %v", latest.PendingQuestions)
	}
	var matches int
	for _, message := range latest.Messages {
		if message.QuestionQuote == "\u9009\u4ec0\u4e48\u989c\u8272\uff1f" && message.Text == answer.Answers["color"] && message.Role == "user" {
			if len(message.QuestionReplies) != 1 || message.QuestionReplies[0].Question != message.QuestionQuote ||
				message.QuestionReplies[0].Answer != message.Text || message.QuestionReplies[0].QuestionItemId != `["clara__question__ask_async","tool-call",0]` {
				t.Fatalf("unexpected structured reply %v", message.QuestionReplies)
			}
			matches++
		}
	}
	if matches != 1 {
		t.Fatalf("found %d quoted answer messages, want one", matches)
	}
}
