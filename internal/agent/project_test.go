package agent

import (
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"testing"

	"clara/internal/blob"
	"clara/internal/channel/wire"
	"clara/internal/db/ent"
	"clara/internal/db/ent/agentcontext"
	"clara/internal/db/ent/delegation"
	"clara/internal/db/ent/event"
	"clara/internal/db/ent/message"
	"clara/internal/db/ent/run"
	"clara/internal/db/ent/submission"
	"clara/internal/runtimesettings"
	"clara/pkg/model"
	entsql "entgo.io/ent/dialect/sql"
)

func testProject(t *testing.T, s *Service, project string) *ent.SidebarGroup {
	t.Helper()
	ctx := t.Context()
	root := "/project-" + project
	if err := s.Blobs.Mkdir(ctx, "one", root, 0755, false); err != nil {
		t.Fatal(err)
	}
	folder, err := s.Blobs.Stat(ctx, "one", root)
	if err != nil {
		t.Fatal(err)
	}
	folderID, err := blob.ResolveFileID(ctx, s.DB.Client, folder.ID)
	if err != nil {
		t.Fatal(err)
	}
	result, err := s.DB.SidebarGroup.Create().SetID(project).SetAccountID("one").
		SetTitle(project).SetPosition(0).SetWorkspaceFolderID(folderID).Save(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Blobs.Scope(blob.ProjectInstructions).Write(ctx, "one", blob.ProjectInstructionsFile(project), []byte("project-instruction-fixture"), 0600, false, true); err != nil {
		t.Fatal(err)
	}
	return result
}

func TestProjectConversationCreationAndMemory(t *testing.T) {
	s := testService(t)
	ctx := t.Context()
	private := testProject(t, s, "private")
	second := testProject(t, s, "another")
	create := func(project, request string) *ent.Conversation {
		t.Helper()
		chat, err := s.CreateInProject(ctx, "one", "", false, project, request)
		if err != nil || chat.GroupID != project {
			t.Fatalf("create project chat: %+v, %v", chat, err)
		}
		return chat
	}
	inside := create(private.ID, "stable-draft")
	if retry := create(private.ID, "stable-draft"); retry.ID != inside.ID {
		t.Fatal("retried project draft created a duplicate conversation")
	}
	if _, err := s.CreateInProject(ctx, "one", "", false, second.ID, "stable-draft"); !errors.Is(err, ErrInvalid) {
		t.Fatalf("reused request for a different project: %v", err)
	}
	if _, err := s.CreateInProject(ctx, "two", "", false, private.ID, "foreign"); !ent.IsNotFound(err) {
		t.Fatalf("foreign project create: %v", err)
	}
	branch, err := s.Branch(ctx, "one", inside.ID, "", "")
	if err != nil || branch.GroupID != private.ID {
		t.Fatalf("branch lost project: %+v, %v", branch, err)
	}

	ordinary := create("", "")
	for _, fixture := range []struct{ id, chat string }{
		{"outside", ordinary.ID}, {"sibling", branch.ID}, {"other-project", create(second.ID, "").ID},
	} {
		err := s.DB.Message.Create().SetKey(fixture.id).SetConversationID(fixture.chat).SetTurnID("").
			SetRole("user").SetBody(fixture.id).SetCreatedAt(0).Exec(ctx)
		if err != nil {
			t.Fatal(err)
		}
	}
	for _, test := range []struct {
		origin *ent.Conversation
		input  MessageSearch
		want   string
	}{
		{inside, MessageSearch{Scope: "all", Query: "sibling"}, "sibling"},
		{inside, MessageSearch{Scope: "all", Message: "outside"}, "outside"},
		{inside, MessageSearch{Owner: ordinary.ID, Around: 1}, "outside"},
		{inside, MessageSearch{Owner: branch.ID, After: 1, Channel: "web"}, "sibling"},
		{ordinary, MessageSearch{Scope: "all", Query: "outside"}, "outside"},
		{ordinary, MessageSearch{Scope: "all", Message: "sibling"}, "sibling"},
	} {
		page, err := s.Recall(ctx, "one", test.origin.ID, test.input)
		if err != nil {
			t.Fatalf("recall %+v: %v", test.input, err)
		}
		if test.want == "" && len(page.Messages) != 0 ||
			test.want != "" && (len(page.Messages) != 1 || page.Messages[0].ID != test.want) {
			t.Fatalf("recall %+v: %+v, want %q", test.input, page, test.want)
		}
	}
	if err := requireSharedMemory(ctx, s.DB.Client, "one", inside.ID); err != nil {
		t.Fatalf("resident cannot manage a project conversation: %v", err)
	}
}

func TestProjectWorkspaceInModelRequest(t *testing.T) {
	s := testService(t)
	ctx := t.Context()
	project := testProject(t, s, "isolated")
	chat, err := s.CreateInProject(ctx, "one", "", false, project.ID, "fixture")
	if err != nil {
		t.Fatal(err)
	}
	root := "/project-" + project.ID
	longInstructions := strings.Repeat("项目规则\n", 5200)
	if err := s.Blobs.Scope(blob.ProjectInstructions).Write(ctx, "one", blob.ProjectInstructionsFile(project.ID), []byte(longInstructions+"project-instruction-fixture"), 0600, false, true); err != nil {
		t.Fatal(err)
	}
	if err := s.Blobs.Scope(blob.Instructions).Write(ctx, "one", "/AGENTS.md", []byte("account-rule-marker"), 0600, false, true); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Blobs.CreatePack(ctx, "one", blob.SkillPacks, "testing"); err != nil {
		t.Fatal(err)
	}
	if err := s.Blobs.Scope(blob.SkillPacks).Write(ctx, "one", "/testing/example/SKILL.md", []byte("account-skill-marker"), 0600, true, false); err != nil {
		t.Fatal(err)
	}
	for name, body := range map[string]string{
		"/uploads/private.txt":       "account-file-marker",
		root + "/AGENTS.md":          longInstructions + "project-rule-marker",
		root + "/uploads/public.txt": "project-file-marker",
	} {
		if err := s.Blobs.Write(ctx, "one", name, []byte(body), 0600, true, false); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.Submit(ctx, "one", chat.ID, SubmitInput{Text: "outside", Paths: []string{"/uploads/private.txt"}, RequestID: "outside"}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("restricted project accepted account attachment: %v", err)
	}
	submission, err := s.Submit(ctx, "one", chat.ID, SubmitInput{Text: "project request", Paths: []string{root + "/uploads/public.txt"}, RequestID: "inside"})
	if err != nil {
		t.Fatal(err)
	}
	capture := &capturedPromptModel{}
	s.Model = capture
	if err := s.run(ctx, job{turn: submission.TurnID, account: "one", conversation: chat.ID, kind: "ordinary", cwd: "local:///"}); err != nil {
		t.Fatal(err)
	}
	if len(capture.calls) == 0 {
		t.Fatal("model was not invoked")
	}
	request := capture.calls[0]
	user := promptLayerText(request, model.MessageRoleUser)
	requirePromptText(t, user, "project-rule-marker", "project-instruction-fixture", "account-rule-marker", "local:///mnt/files/", "public.txt")
	if strings.Contains(user, "account-file-marker") {
		t.Fatalf("a file outside the selected folder entered the project: %s", user)
	}
}

func TestProjectBoundaryRebuildsWorkingContext(t *testing.T) {
	s := testService(t)
	ctx := t.Context()
	supervisor, _ := supervisorTest(t, s)
	chat := ordinaryTest(t, s)
	project := testProject(t, s, "private-boundary")
	oldContext := `[{"role":"user","content":[{"type":"text","text":"old-tool-result"}]}]`
	if err := s.DB.Write(ctx, func(tx *ent.Tx) error {
		if err := tx.Conversation.UpdateOneID(chat.ID).SetQueuePaused(true).SetSeed([]byte(oldContext)).Exec(ctx); err != nil {
			return err
		}
		if err := tx.AgentContext.Update().Where(agentcontext.ConversationIDEQ(chat.ID)).
			SetHistory([]byte(oldContext)).SetPromptWindow([]byte("{}")).Exec(ctx); err != nil {
			return err
		}
		checkpoint := []byte(`{"History":` + oldContext + `}`)
		if err := tx.Run.CreateBulk(
			tx.Run.Create().SetID("old-turn").SetConversationID(chat.ID).SetKind(run.KindOrdinary).
				SetState(run.StateCompleted).SetSequence(1).SetStartedAt(0).SetCheckpoint(checkpoint),
			tx.Run.Create().SetID("unknown-turn").SetConversationID(chat.ID).SetKind(run.KindOrdinary).
				SetState(run.StateInterrupted).SetSequence(2).SetStartedAt(0).SetCheckpoint(checkpoint),
		).Exec(ctx); err != nil {
			return err
		}
		newMessage := func(key, role, body string, at int64) *ent.MessageCreate {
			return tx.Message.Create().SetKey(key).SetConversationID(chat.ID).SetTurnID("old-turn").
				SetRole(role).SetBody(body).SetCreatedAt(at)
		}
		if err := tx.Message.CreateBulk(
			newMessage("visible-input", "user", "visible-user", 0),
			newMessage("visible-file", "user", "", 0).SetSendKey("visible-input").SetAttachment(json.RawMessage(`{"path":"/secret.txt","name":"secret.txt"}`)),
			newMessage("visible-delegation", "clara", "visible-task", 1),
			newMessage("visible-channel", "channel", "visible-external", 2).SetChannelID("telegram-binding").SetChannelLabel("Telegram").
				SetChannelSource(&wire.InboundSource{Platform: "telegram", QuotedText: "earlier group message"}),
			newMessage("visible-answer", "assistant", "visible-answer", 0),
			newMessage("pending-input", "user", "pending-message", 0),
		).Exec(ctx); err != nil {
			return err
		}
		if err := tx.Submission.Create().SetKey("pending-input").SetConversationID(chat.ID).
			SetBody("pending-message").SetDraft("pending-message").SetMode(submission.ModeQueue).
			SetStatus(submission.StatusQueued).SetCreatedAt(0).Exec(ctx); err != nil {
			return err
		}
		return tx.Goal.Create().SetID("old-goal").SetConversationID(chat.ID).SetObjective("visible-goal").
			SetState("paused").SetSummary("old-goal-summary").SetTurnBudget(5).SetTokenBudget(0).Exec(ctx)
	}); err != nil {
		t.Fatal(err)
	}
	if err := s.Emit(ctx, chat.ID, "", "plan", `{"steps":[{"text":"old-plan"}]}`); err != nil {
		t.Fatal(err)
	}
	// Queue the delegation first, then restore the unacknowledged interruption.
	if err := s.DB.Run.UpdateOneID("unknown-turn").SetAcknowledged(true).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	receipt := dispatchTest(t, s, supervisor, manageInput{ID: chat.ID, Text: "outside delegate"})
	if receipt.Status != "queued" {
		t.Fatalf("delegation fixture not queued: %+v", receipt)
	}
	if err := s.DB.Run.UpdateOneID("unknown-turn").SetAcknowledged(false).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := s.MoveProjectConversation(ctx, "one", chat.ID, project.ID, nil, SidebarOrder{}); err != nil {
		t.Fatal(err)
	}
	working, err := s.DB.AgentContext.Query().Where(agentcontext.ConversationIDEQ(chat.ID)).Only(ctx)
	if err != nil || len(working.PromptWindow) != 0 {
		t.Fatalf("old prompt window was retained: %+v, %v", working, err)
	}
	history := string(working.History)
	for _, forbidden := range []string{"old-tool-result", "pending-message", "secret.txt"} {
		if strings.Contains(history, forbidden) {
			t.Fatalf("working context retained %q: %s", forbidden, history)
		}
	}
	requirePromptText(t, history, "visible-user", "visible-answer")
	countTest(t, 2, s.DB.Run.Query().Where(run.ConversationIDEQ(chat.ID), run.CheckpointIsNil()))
	countTest(t, 1, s.DB.Run.Query().Where(run.IDEQ("unknown-turn"), run.StateEQ(run.StateInterrupted), run.AcknowledgedEQ(false)))
	stored, err := s.DB.Message.Query().Where(message.KeyEQ("visible-file")).Only(ctx)
	if err != nil || !strings.Contains(string(stored.Attachment), "secret.txt") {
		t.Fatalf("source attachment lost: %+v, %v", stored, err)
	}
	countTest(t, 1, s.DB.Delegation.Query().Where(delegation.IDEQ(receipt.ID), delegation.StatusEQ("pending")))
	plan, err := s.DB.Event.Query().Where(event.ConversationIDEQ(chat.ID), event.KindEQ("plan")).
		Order(event.ByID(entsql.OrderDesc())).First(ctx)
	if err != nil || plan.Body != "{}" {
		t.Fatalf("old plan was retained: %+v, %v", plan, err)
	}
	goal, err := s.Goal(ctx, "one", chat.ID)
	if err != nil || goal.Objective != "visible-goal" || goal.Summary != "old-goal-summary" || goal.State != "paused" {
		t.Fatalf("legacy goal history changed: %+v, %v", goal, err)
	}
	branch, err := s.Branch(ctx, "one", chat.ID, "", "visible-answer")
	if err != nil {
		t.Fatal(err)
	}
	if seed := string(branch.Seed); strings.Contains(seed, "old-tool-result") || strings.Contains(seed, "secret.txt") || !strings.Contains(seed, "visible-answer") {
		t.Fatalf("historical branch leaked old working data: %s", seed)
	}
	cloned, err := s.DB.Message.Query().Where(message.KeyEQ(branchMessageKey(branch.ID, "visible-channel")),
		message.ChannelIDEQ("telegram-binding"), message.ChannelLabelEQ("Telegram")).Only(ctx)
	if err != nil || cloned.ChannelSource == nil || cloned.ChannelSource.QuotedText != "earlier group message" {
		t.Fatalf("branched channel message lost its quote: %+v, %v", cloned, err)
	}
	for _, rebuilt := range []struct {
		history []byte
		key     func(string) string
	}{{working.History, func(key string) string { return key }}, {branch.Seed, func(key string) string { return branchMessageKey(branch.ID, key) }}} {
		var history []model.Message
		if err := json.Unmarshal(rebuilt.history, &history); err != nil || len(history) != 4 {
			t.Fatalf("rebuilt history: %s: %v", rebuilt.history, err)
		}
		expectedModelInput{
			channel: "web", id: rebuilt.key("visible-input"), event: "user", timestamp: "1970-01-01T00:00:00Z", body: "visible-user",
		}.check(t, history[0])
		expectedModelInput{
			channel: "internal", id: rebuilt.key("visible-delegation"), event: "clara", timestamp: "1970-01-01T00:00:00.001Z", body: "visible-task",
		}.check(t, history[1])
		header, body, ok := modelInputHeader(history[2])
		if !ok || header.channel != "telegram-binding" || header.id != rebuilt.key("visible-channel") || header.event != "channel" ||
			header.createdAt != 2 || header.source == nil || header.source.Platform != "telegram" ||
			body != "Replying to the following message:\nearlier group message\n\nvisible-external" {
			t.Fatalf("rebuilt channel input = %+v, %q", header, body)
		}
	}
}

func TestProjectHistoryAcrossBatchesAndChannelQuote(t *testing.T) {
	s := testService(t)
	ctx := t.Context()
	chat := ordinaryTest(t, s)
	project := testProject(t, s, "history")
	limit := s.Blobs.Limits().QuoteChars
	quote := strings.Repeat("文", limit) + "quote-tail"
	var oldest *ent.Message
	err := s.DB.Write(ctx, func(tx *ent.Tx) error {
		var err error
		oldest, err = tx.Message.Create().SetKey("oldest").SetConversationID(chat.ID).SetTurnID("").SetRole("channel").SetBody("first-message").
			SetChannelID("telegram-binding").SetChannelLabel("Telegram").SetChannelSource(&wire.InboundSource{Platform: "telegram", QuotedText: quote}).SetCreatedAt(1).Save(ctx)
		if err != nil {
			return err
		}
		for i := range 200 {
			if err := tx.Message.Create().SetKey("more-" + strconv.Itoa(i)).SetConversationID(chat.ID).SetTurnID("").SetRole("user").SetBody("message").SetCreatedAt(int64(i + 2)).Exec(ctx); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.MoveProjectConversation(ctx, "one", chat.ID, project.ID, nil, SidebarOrder{}); err != nil {
		t.Fatal(err)
	}
	working, err := s.DB.AgentContext.Query().Where(agentcontext.ConversationIDEQ(chat.ID)).Only(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var history []model.Message
	if err := json.Unmarshal(working.History, &history); err != nil || len(history) != 201 {
		t.Fatalf("rebuilt %d messages: %v", len(history), err)
	}
	requirePromptText(t, string(working.History), "first-message", messageReference(oldest), "quote_offset="+strconv.Itoa(limit))
	page, err := s.recall(ctx, "one", chat.ID, MessageSearch{Message: messageReference(oldest), QuoteOffset: limit}, true)
	if err != nil || len(page.Messages) != 1 || page.Messages[0].ChannelSource == nil || page.Messages[0].ChannelSource.QuotedText != "quote-tail" {
		t.Fatalf("missing quote tail: %+v, %v", page, err)
	}
	values := runtimesettings.Defaults()
	values.Overrides.HistoryBytes = len("message")
	settings, err := runtimesettings.OpenWithDefaults(ctx, s.DB, values)
	if err != nil {
		t.Fatal(err)
	}
	s.Blobs.UseRuntimeSettings(settings)
	last, err := s.DB.Message.Query().Where(message.KeyEQ("more-199")).Only(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var retried historySource
	if err := s.DB.Read(ctx, func(tx *ent.Tx) error {
		var err error
		retried, err = s.retryHistory(ctx, tx, chat, retryTarget{input: []*ent.Message{last}})
		return err
	}); err != nil {
		t.Fatal(err)
	}
	serialized, err := json.Marshal(retried.history)
	if err != nil || len(retried.history) != 2 || !strings.Contains(string(serialized), "before_seq=") {
		t.Fatalf("missing history cursor: count=%d, %v", len(retried.history), err)
	}

}
